package cli

import (
	"os"
	"slices"
	"strings"

	"github.com/rs/zerolog/log"
	"github.com/traefik/paerser/cli"
	"github.com/traefik/paerser/env"
	"github.com/traefik/paerser/file"
	"github.com/traefik/paerser/flag"
)

// FileLoader loads a configuration from a file.
type FileLoader struct {
	ConfigFileFlag string
	filename       string
	ignoredFlags   []string
	ignoredEnvVars []string
}

// GetFilename returns the configuration file if any.
func (f *FileLoader) GetFilename() string {
	return f.filename
}

// Load loads the command's configuration from a file either specified with the -traefik.configfile flag, or from default locations.
func (f *FileLoader) Load(args []string, cmd *cli.Command) (bool, error) {
	ref, err := flag.Parse(args, cmd.Configuration)
	if err != nil {
		_ = cmd.PrintHelp(os.Stdout)
		return false, err
	}

	configFileFlag := "traefik.configfile"
	if _, ok := ref["traefik.configFile"]; ok {
		configFileFlag = "traefik.configFile"
	}

	if f.ConfigFileFlag != "" {
		configFileFlag = "traefik." + f.ConfigFileFlag
		if _, ok := ref[strings.ToLower(configFileFlag)]; ok {
			configFileFlag = "traefik." + strings.ToLower(f.ConfigFileFlag)
		}
	}

	configFile, err := loadConfigFiles(ref[configFileFlag], cmd.Configuration)
	if err != nil {
		return false, err
	}

	f.filename = configFile

	if configFile == "" {
		return false, nil
	}

	log.Printf("Configuration loaded from file: %s", configFile)

	content, _ := os.ReadFile(configFile)
	log.Debug().Str("configFile", configFile).Bytes("content", content).Send()

	f.ignoredFlags = findIgnoredFlags(ref, configFileFlag)
	f.ignoredEnvVars = findIgnoredEnvVars(configFileFlag, cmd)

	return true, nil
}

// WarnIgnoredConfiguration logs a warning when a configuration file was loaded while CLI flags or TRAEFIK_* environment variables were also set.
// It must be called once the logger is set up, because the logs emitted while the configuration is loading are hidden.
func (f *FileLoader) WarnIgnoredConfiguration() {
	var sources []string
	if len(f.ignoredFlags) > 0 {
		sources = append(sources, "CLI flags: "+strings.Join(f.ignoredFlags, ", "))
	}
	if len(f.ignoredEnvVars) > 0 {
		sources = append(sources, "environment variables: "+strings.Join(f.ignoredEnvVars, ", "))
	}

	if len(sources) == 0 {
		return
	}

	log.Warn().Msgf("Configuration loaded from file %s, the following options are ignored: %s. "+
		"The configuration file, CLI flags, and environment variables are mutually exclusive.",
		f.filename, strings.Join(sources, "; "))
}

func findIgnoredFlags(ref map[string]string, configFileFlag string) []string {
	var ignored []string
	for key := range ref {
		if strings.EqualFold(key, configFileFlag) {
			continue
		}
		ignored = append(ignored, "--"+strings.TrimPrefix(key, "traefik."))
	}
	slices.Sort(ignored)

	return ignored
}

func findIgnoredEnvVars(configFileFlag string, cmd *cli.Command) []string {
	configFileEnvVar := envVarName(configFileFlag)

	var ignored []string
	for _, v := range env.FindPrefixedEnvVars(os.Environ(), env.DefaultNamePrefix, cmd.Configuration) {
		name, _, _ := strings.Cut(v, "=")
		if strings.EqualFold(name, configFileEnvVar) {
			continue
		}
		ignored = append(ignored, name)
	}
	slices.Sort(ignored)

	return ignored
}

// envVarName converts a flag key like "traefik.configFile" to its environment
// variable equivalent like "TRAEFIK_CONFIGFILE".
func envVarName(flagKey string) string {
	name := strings.TrimPrefix(flagKey, "traefik.")
	name = strings.ReplaceAll(name, ".", "_")
	return env.DefaultNamePrefix + strings.ToUpper(name)
}

// loadConfigFiles tries to decode the given configuration file and all default locations for the configuration file.
// It stops as soon as decoding one of them is successful.
func loadConfigFiles(configFile string, element any) (string, error) {
	finder := cli.Finder{
		BasePaths:  []string{"/etc/traefik/traefik", "$XDG_CONFIG_HOME/traefik", "$HOME/.config/traefik", "./traefik"},
		Extensions: []string{"toml", "yaml", "yml"},
	}

	filePath, err := finder.Find(configFile)
	if err != nil {
		return "", err
	}

	if len(filePath) == 0 {
		return "", nil
	}

	if err := file.Decode(filePath, element); err != nil {
		return "", err
	}
	return filePath, nil
}
