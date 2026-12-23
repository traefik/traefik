package tcp

import (
	"cmp"
	"fmt"
	"net"
	"slices"
	"sort"
	"strings"

	"github.com/rs/zerolog/log"
	"github.com/traefik/traefik/v3/pkg/muxer"
	"github.com/traefik/traefik/v3/pkg/rules"
	"github.com/traefik/traefik/v3/pkg/tcp"
	"github.com/traefik/traefik/v3/pkg/types"
	"github.com/vulcand/predicate"
)

// ConnData contains TCP connection metadata.
type ConnData struct {
	serverName string
	remoteIP   string
	alpnProtos []string
}

// NewConnData builds a connData struct from the given parameters.
func NewConnData(serverName string, remoteAddr net.Addr, alpnProtos []string) (ConnData, error) {
	remoteIP, _, err := net.SplitHostPort(remoteAddr.String())
	if err != nil {
		return ConnData{}, fmt.Errorf("parsing remote address %q: %w", remoteAddr.String(), err)
	}

	return ConnData{
		// As per https://datatracker.ietf.org/doc/html/rfc6066:
		// > The hostname is represented as a byte string using ASCII encoding without a trailing dot.
		// so there is no need to trim a potential trailing dot
		serverName: types.CanonicalDomain(serverName),
		remoteIP:   remoteIP,
		alpnProtos: alpnProtos,
	}, nil
}

// Muxer defines a muxer that handles TCP routing with rules.
type Muxer struct {
	routes routes

	parser              predicate.Parser
	parserV2            predicate.Parser
	providersPrecedence []string
}

// NewMuxer returns a TCP muxer.
func NewMuxer(providersPrecedence []string) (*Muxer, error) {
	var matcherNames []string
	for matcherName := range tcpFuncs {
		matcherNames = append(matcherNames, matcherName)
	}

	parser, err := rules.NewParser(matcherNames)
	if err != nil {
		return nil, fmt.Errorf("error while creating rules parser: %w", err)
	}

	var matchersV2 []string
	for matcher := range tcpFuncsV2 {
		matchersV2 = append(matchersV2, matcher)
	}

	parserV2, err := rules.NewParser(matchersV2)
	if err != nil {
		return nil, fmt.Errorf("error while creating v2 rules parser: %w", err)
	}

	providersPrecedence = slices.Clone(providersPrecedence)
	slices.Reverse(providersPrecedence)

	return &Muxer{
		parser:              parser,
		parserV2:            parserV2,
		providersPrecedence: providersPrecedence,
	}, nil
}

// Match returns the handler of the first route matching the connection metadata,
// and whether the match is exactly from the rule HostSNI(*).
func (m *Muxer) Match(meta ConnData) (tcp.Handler, bool) {
	for _, route := range m.routes {
		if route.matchers.match(meta) {
			return route.handler, route.catchAll
		}
	}

	return nil, false
}

type sniKind uint8

const (
	sniKindNone sniKind = iota
	sniKindCatchAll
	sniKindWildcard
	sniKindExact
)

// SNISpecificity describes the specificity of a positive HostSNI matcher that matched a connection.
type SNISpecificity struct {
	kind        sniKind
	suffixLen   int
	singleLabel bool
}

// IsExact reports whether the matched HostSNI is an exact hostname (neither wildcard nor catch-all).
func (s SNISpecificity) IsExact() bool {
	return s.kind == sniKindExact
}

// Compare compares s with other.
// It returns a positive value if s is more specific than other,
// 0 if they are equally specific, and a negative value if s is less specific.
func (s SNISpecificity) Compare(other SNISpecificity) int {
	if c := cmp.Compare(s.kind, other.kind); c != 0 {
		return c
	}

	if s.kind != sniKindWildcard {
		return 0
	}

	if c := cmp.Compare(s.suffixLen, other.suffixLen); c != 0 {
		return c
	}

	switch {
	case s.singleLabel && !other.singleLabel:
		return 1
	case !s.singleLabel && other.singleLabel:
		return -1
	default:
		return 0
	}
}

func sniSpecificity(hostExpr string) SNISpecificity {
	hostExpr = strings.TrimSuffix(hostExpr, ".")

	switch {
	case hostExpr == "":
		return SNISpecificity{kind: sniKindNone}
	case hostExpr == "*":
		return SNISpecificity{kind: sniKindCatchAll}
	case strings.HasPrefix(hostExpr, "**."):
		return SNISpecificity{
			kind:        sniKindWildcard,
			suffixLen:   len(hostExpr) - len("**."),
			singleLabel: false,
		}
	case strings.HasPrefix(hostExpr, "*."):
		return SNISpecificity{
			kind:        sniKindWildcard,
			suffixLen:   len(hostExpr) - len("*."),
			singleLabel: true,
		}
	default:
		return SNISpecificity{kind: sniKindExact}
	}
}

// MatchResult contains the matched route handler and metadata from MatchRoute.
type MatchResult struct {
	Handler        tcp.Handler
	CatchAll       bool
	SNISpecificity SNISpecificity
}

// MatchRoute returns the first route matching the connection metadata along with
// whether the match is from a bare HostSNI(`*`) rule and the specificity of its matched HostSNI matcher.
func (m *Muxer) MatchRoute(meta ConnData) MatchResult {
	for _, route := range m.routes {
		if matched, spec := route.matchers.matchWithSpecificity(meta); matched {
			return MatchResult{
				Handler:        route.handler,
				CatchAll:       route.catchAll,
				SNISpecificity: spec,
			}
		}
	}

	return MatchResult{}
}

// GetRulePriority computes the priority for a given rule.
// The priority is calculated using the length of rule, the stars of a double wildcard host not counting.
// There is a special case where the HostSNI(`*`) has a priority of -1.
func GetRulePriority(rule string) int {
	ruleTree, err := parseRuleTree(rule)
	if err != nil {
		return len(rule)
	}

	// Special case for when the catchAll fallback is present.
	// When no user-defined priority is found, the lowest computable priority minus one is used,
	// in order to make the fallback the last to be evaluated.
	if ruleTree.RuleLeft == nil && ruleTree.RuleRight == nil && len(ruleTree.Value) == 1 &&
		ruleTree.Value[0] == "*" && strings.EqualFold(ruleTree.Matcher, "HostSNI") {
		return -1
	}

	priority := len(rule)
	for _, host := range ruleTree.ParsePositiveMatchers([]string{"HostSNI"}) {
		priority -= muxer.DoubleWildcardPenalty(host)
	}

	return priority
}

// AddRoute adds a new route, associated to the given handler, at the given
// priority, to the muxer.
func (m *Muxer) AddRoute(rule string, syntax string, priority int, providerName string, handler tcp.Handler) error {
	var parse any
	var err error
	var matcherFuncs map[string]func(*matchersTree, ...string) error

	switch syntax {
	case "v2":
		parse, err = m.parserV2.Parse(rule)
		if err != nil {
			return fmt.Errorf("error while parsing rule %s: %w", rule, err)
		}

		matcherFuncs = tcpFuncsV2
	default:
		parse, err = m.parser.Parse(rule)
		if err != nil {
			return fmt.Errorf("error while parsing rule %s: %w", rule, err)
		}

		matcherFuncs = tcpFuncs
	}

	buildTree, ok := parse.(rules.TreeBuilder)
	if !ok {
		return fmt.Errorf("error while parsing rule %s", rule)
	}

	ruleTree := buildTree()

	var matchers matchersTree
	err = matchers.addRule(ruleTree, matcherFuncs)
	if err != nil {
		return fmt.Errorf("error while adding rule %s: %w", rule, err)
	}

	var catchAll bool
	if ruleTree.RuleLeft == nil && ruleTree.RuleRight == nil && len(ruleTree.Value) == 1 {
		catchAll = ruleTree.Value[0] == "*" && strings.EqualFold(ruleTree.Matcher, "HostSNI")
	}

	newRoute := &route{
		handler:          handler,
		matchers:         matchers,
		catchAll:         catchAll,
		priority:         priority,
		providerPriority: slices.Index(m.providersPrecedence, providerName),
	}
	m.routes = append(m.routes, newRoute)

	sort.Sort(m.routes)

	return nil
}

// HasRoutes returns whether the muxer has routes.
func (m *Muxer) HasRoutes() bool {
	return len(m.routes) > 0
}

// ParseHostSNI extracts the positive HostSNI matchers values (not negated) declared in a rule.
// This is a first naive implementation used in TCP routing.
func ParseHostSNI(rule string) ([]string, error) {
	ruleTree, err := parseRuleTree(rule)
	if err != nil {
		return nil, err
	}

	return ruleTree.ParsePositiveMatchers([]string{"HostSNI"}), nil
}

// parseRuleTree parses the rule with every TCP matcher known, whatever the syntax.
func parseRuleTree(rule string) (*rules.Tree, error) {
	var matchers []string
	for matcher := range tcpFuncs {
		matchers = append(matchers, matcher)
	}
	for matcher := range tcpFuncsV2 {
		matchers = append(matchers, matcher)
	}

	parser, err := rules.NewParser(matchers)
	if err != nil {
		return nil, err
	}

	parse, err := parser.Parse(rule)
	if err != nil {
		return nil, err
	}

	buildTree, ok := parse.(rules.TreeBuilder)
	if !ok {
		return nil, fmt.Errorf("error while parsing rule %s", rule)
	}

	return buildTree(), nil
}

// routes implements sort.Interface.
type routes []*route

// Len implements sort.Interface.
func (r routes) Len() int { return len(r) }

// Swap implements sort.Interface.
func (r routes) Swap(i, j int) { r[i], r[j] = r[j], r[i] }

// Less implements sort.Interface.
func (r routes) Less(i, j int) bool {
	return r[i].priority > r[j].priority ||
		(r[i].priority == r[j].priority && r[i].providerPriority > r[j].providerPriority)
}

// route holds the matchers to match TCP route,
// and the handler that will serve the connection.
type route struct {
	// matchers tree structure reflecting the rule.
	matchers matchersTree
	// handler responsible for handling the route.
	handler tcp.Handler
	// catchAll indicates whether the route rule has exactly the catchAll value (HostSNI(`*`)).
	catchAll bool
	// priority is used to disambiguate between two (or more) rules that would
	// all match for a given request.
	// Computed from the matching rule length, if not user-set.
	priority int
	// providerPriority is used to disambiguate between two (or more) rules that would all match for a given request and have the same priority.
	providerPriority int
}

// matchersTree represents the matchers tree structure.
type matchersTree struct {
	// matcher is a matcher func used to match connection properties.
	// If matcher is not nil, it means that this matcherTree is a leaf of the tree.
	// It is therefore mutually exclusive with left and right.
	matcher func(ConnData) bool
	// sniSpecificity returns the SNI specificity of this leaf when it matches meta,
	// or a zero SNISpecificity when this leaf is not a positive HostSNI matcher.
	sniSpecificity func(ConnData) SNISpecificity
	// operator to combine the evaluation of left and right leaves.
	operator string
	// Mutually exclusive with matcher.
	left  *matchersTree
	right *matchersTree
}

func (m *matchersTree) match(meta ConnData) bool {
	if m == nil {
		// This should never happen as it should have been detected during parsing.
		log.Warn().Msg("Rule matcher is nil")
		return false
	}

	if m.matcher != nil {
		return m.matcher(meta)
	}

	switch m.operator {
	case "or":
		return m.left.match(meta) || m.right.match(meta)
	case "and":
		return m.left.match(meta) && m.right.match(meta)
	default:
		// This should never happen as it should have been detected during parsing.
		log.Warn().Str("operator", m.operator).Msg("Invalid rule operator")
		return false
	}
}

func (m *matchersTree) matchWithSpecificity(meta ConnData) (bool, SNISpecificity) {
	if m == nil {
		// This should never happen as it should have been detected during parsing.
		log.Warn().Msg("Rule matcher is nil")
		return false, SNISpecificity{}
	}

	if m.matcher != nil {
		if !m.matcher(meta) {
			return false, SNISpecificity{}
		}

		if m.sniSpecificity != nil {
			return true, m.sniSpecificity(meta)
		}

		return true, SNISpecificity{}
	}

	switch m.operator {
	case "or":
		leftMatched, leftSpec := m.left.matchWithSpecificity(meta)
		if leftMatched && leftSpec.IsExact() {
			return true, leftSpec
		}

		rightMatched, rightSpec := m.right.matchWithSpecificity(meta)
		switch {
		case leftMatched && rightMatched:
			if rightSpec.Compare(leftSpec) > 0 {
				return true, rightSpec
			}
			return true, leftSpec
		case leftMatched:
			return true, leftSpec
		case rightMatched:
			return true, rightSpec
		default:
			return false, SNISpecificity{}
		}
	case "and":
		leftMatched, leftSpec := m.left.matchWithSpecificity(meta)
		if !leftMatched {
			return false, SNISpecificity{}
		}

		rightMatched, rightSpec := m.right.matchWithSpecificity(meta)
		if !rightMatched {
			return false, SNISpecificity{}
		}

		if rightSpec.Compare(leftSpec) > 0 {
			return true, rightSpec
		}
		return true, leftSpec
	default:
		// This should never happen as it should have been detected during parsing.
		log.Warn().Str("operator", m.operator).Msg("Invalid rule operator")
		return false, SNISpecificity{}
	}
}

type matcherFuncs map[string]func(*matchersTree, ...string) error

func (m *matchersTree) addRule(rule *rules.Tree, funcs matcherFuncs) error {
	switch rule.Matcher {
	case "and", "or":
		m.operator = rule.Matcher
		m.left = &matchersTree{}
		err := m.left.addRule(rule.RuleLeft, funcs)
		if err != nil {
			return err
		}

		m.right = &matchersTree{}
		return m.right.addRule(rule.RuleRight, funcs)
	default:
		err := rules.CheckRule(rule)
		if err != nil {
			return err
		}

		err = funcs[rule.Matcher](m, rule.Value...)
		if err != nil {
			return err
		}

		if rule.Not {
			matcherFunc := m.matcher
			m.matcher = func(meta ConnData) bool {
				return !matcherFunc(meta)
			}
			m.sniSpecificity = nil
		}
	}

	return nil
}
