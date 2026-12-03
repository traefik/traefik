package compress

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
)

const acceptEncodingHeader = "Accept-Encoding"

const (
	brotliName    = "br"
	gzipName      = "gzip"
	zstdName      = "zstd"
	identityName  = "identity"
	wildcardName  = "*"
	notAcceptable = "not_acceptable"
)

type Encoding struct {
	Type   string
	Weight float64
}

func (c *compress) getCompressionEncoding(acceptEncoding []string) string {
	// RFC says: An Accept-Encoding header field with a field value that is empty implies that the user agent does not want any content coding in response.
	// https://datatracker.ietf.org/doc/html/rfc9110#name-accept-encoding
	if len(acceptEncoding) == 1 && acceptEncoding[0] == "" {
		return identityName
	}

	acceptableEncodings := parseAcceptableEncodings(acceptEncoding, c.supportedEncodings)

	// An empty Accept-Encoding header field would have been handled earlier.
	// If empty, it means no encoding is supported, we do not encode.
	if len(acceptableEncodings) == 0 {
		// TODO: return 415 status code instead of deactivating the compression, if the backend was not to compress as well.
		return notAcceptable
	}

	slices.SortFunc(acceptableEncodings, func(a, b Encoding) int {
		if a.Weight == b.Weight {
			// At same weight, we want to prioritize based on the encoding priority.
			// the lower the index, the higher the priority.
			return cmp.Compare(c.supportedEncodings[a.Type], c.supportedEncodings[b.Type])
		}
		return cmp.Compare(b.Weight, a.Weight)
	})

	if acceptableEncodings[0].Type == wildcardName {
		if c.defaultEncoding == "" {
			return c.encodings[0]
		}

		return c.defaultEncoding
	}

	return acceptableEncodings[0].Type
}

// parseAcceptableEncodings returns the supported encodings accepted by the given Accept-Encoding values,
// in order of first appearance, with the highest weight seen for each.
// The result holds at most one entry per supported encoding,
// and parsing does not allocate per token, whatever the size of the header.
func parseAcceptableEncodings(acceptEncoding []string, supportedEncodings map[string]int) []Encoding {
	var encodings []Encoding

	for _, line := range acceptEncoding {
		for rest := line; rest != ""; {
			var item string
			item, rest, _ = strings.Cut(rest, ",")

			name, params, _ := strings.Cut(item, ";")
			name = strings.TrimSpace(name)

			if _, ok := supportedEncodings[name]; !ok {
				continue
			}

			// If no "q" parameter is present, the default weight is 1.
			// https://www.rfc-editor.org/rfc/rfc9110.html#name-quality-values
			weight := 1.0
			// Whitespace around "=" is tolerated, so that a weight such as "gzip;q = 0" is still honored.
			// The "q" parameter name is case-insensitive.
			if key, value, ok := strings.Cut(params, "="); ok && strings.EqualFold(strings.TrimSpace(key), "q") {
				// An invalid weight makes the encoding not acceptable.
				weight, _ = parseQValue(strings.TrimSpace(value))
			}

			// If the weight is 0, the encoding is not acceptable.
			// We can skip the encoding.
			if weight == 0 {
				continue
			}

			if i := slices.IndexFunc(encodings, func(e Encoding) bool { return e.Type == name }); i >= 0 {
				encodings[i].Weight = max(encodings[i].Weight, weight)
				continue
			}

			if encodings == nil {
				encodings = make([]Encoding, 0, len(supportedEncodings))
			}

			encodings = append(encodings, Encoding{
				Type:   name,
				Weight: weight,
			})
		}
	}

	return encodings
}

// parseQValue parses a quality value as defined by RFC 9110:
//
//	qvalue = ( "0" [ "." 0*3DIGIT ] ) / ( "1" [ "." 0*3("0") ] )
//
// The syntax is checked before calling strconv.ParseFloat,
// which allocates an error on invalid input.
// https://www.rfc-editor.org/rfc/rfc9110.html#name-quality-values
func parseQValue(s string) (float64, bool) {
	intPart, decimals, _ := strings.Cut(s, ".")

	if intPart != "0" && intPart != "1" {
		return 0, false
	}

	if len(decimals) > 3 || strings.ContainsFunc(decimals, isNotDigit) {
		return 0, false
	}

	w, err := strconv.ParseFloat(s, 64)
	if err != nil || w > 1 {
		return 0, false
	}

	return w, true
}

func isNotDigit(r rune) bool {
	return r < '0' || r > '9'
}
