// Package config reads the optional config file of shoulder. The file is
// TOML. shoulder reads the part of TOML that the file needs: comments, the
// [keys] table, and settings with a string, a boolean or an array of
// strings as the value.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Binding is one setting of the [keys] table: an action and its keys.
type Binding struct {
	Action string
	Keys   []string
	Line   int
}

// AgentProfile holds the raw settings from one [agents.<name>] table in
// config.toml. Nil pointers mark fields that were not set in the file so they
// can be merged over built-in defaults.
type AgentProfile struct {
	Name            string
	Line            int
	Command         *string
	Args            *[]string
	LogParser       *string
	Paste           *string
	Submit          *string
	Interrupt       *string
	ApproveYes      *string
	ApproveNo       *string
	ResumeCommand   *string
	InstallLinux    *string
	InstallDarwin   *string
	InstallWindows  *string
	Verified        *bool
	VerifiedVersion *string
	VerifiedOS      *string
}

// BrowserProfile holds a custom browser definition from [share.browsers.<name>].
type BrowserProfile struct {
	Name     string
	Line     int
	Command  *string
	Args     *[]string
	Protocol *string // "cdp" | "bidi"
}

// ShareConfig holds optional settings from [share] and [share.browsers.<name>].
type ShareConfig struct {
	Target   *string
	Via      *string
	ReadOnly *bool
	Port     *int
	CDPURL   *string
	Browsers map[string]BrowserProfile
}

// GateConfig holds optional settings from the [gate] table in config.toml.
type GateConfig struct {
	Countdown *time.Duration
	Keywords  *[]string
}

// VoiceConfig holds optional settings from the [voice] table in config.toml.
type VoiceConfig struct {
	STTURL      *string
	Model       *string
	Language    *string
	Device      *string
	AllowRemote *bool
	APIKeyEnv   *string
}

// Config is the content of the config file. The settings before the first
// table are the defaults of the flags. A nil pointer is a setting that the
// file does not set.
type Config struct {
	Path   string
	Keys   []Binding
	Agents map[string]AgentProfile
	Gate   GateConfig
	Voice  VoiceConfig
	Share  ShareConfig

	Since    *time.Duration
	All      *bool
	Signs    *bool
	Splits   *bool
	HideDone *bool
	Editor   string
}

// settings lists the names of the settings before the first table.
var settings = []string{"since", "all", "signs", "splits", "hide_done", "editor"}

// Path returns the path of the config file. It reports true when the user
// set the path with HS_CONFIG, HEAD_AND_SHOULDER_CONFIG, or SHOULDER_CONFIG.
func Path() (string, bool) {
	if p := os.Getenv("HS_CONFIG"); p != "" {
		return p, true
	}
	if p := os.Getenv("HEAD_AND_SHOULDER_CONFIG"); p != "" {
		return p, true
	}
	if p := os.Getenv("SHOULDER_CONFIG"); p != "" {
		return p, true
	}
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		if d, err := os.UserConfigDir(); err == nil && d != "" {
			dir = d
		} else {
			h, _ := os.UserHomeDir()
			dir = filepath.Join(h, ".config")
		}
	}
	return filepath.Join(dir, "head_and_shoulder", "config.toml"), false
}

// Load reads the config file. A missing file gives an empty config, unless
// SHOULDER_CONFIG names it.
func Load() (Config, error) {
	p, named := Path()
	b, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) && !named {
			return Config{Path: p}, nil
		}
		return Config{Path: p}, err
	}
	c, err := Parse(b)
	c.Path = p
	if err != nil {
		return c, fmt.Errorf("%s: %w", p, err)
	}
	return c, nil
}

var bareKey = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// Parse reads the content of a config file. It ignores a UTF-8 byte order
// mark at the start.
func Parse(b []byte) (Config, error) {
	b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))
	var c Config
	table := ""
	agentName := ""
	browserName := ""
	seen := map[string]int{}
	for i, line := range strings.Split(string(b), "\n") {
		n := i + 1
		s := strings.TrimSpace(line)
		if s == "" || s[0] == '#' {
			continue
		}
		if s[0] == '[' {
			end := strings.IndexByte(s, ']')
			if end < 0 || strings.HasPrefix(s, "[[") || !isComment(s[end+1:]) {
				return c, fmt.Errorf("line %d: write a table header as [name]", n)
			}
			table = strings.TrimSpace(s[1:end])
			agentName = ""
			browserName = ""
			switch {
			case table == "keys", table == "gate", table == "voice", table == "share":
			case strings.HasPrefix(table, "share.browsers."):
				bn := strings.TrimSpace(strings.TrimPrefix(table, "share.browsers."))
				if !bareKey.MatchString(bn) {
					return c, fmt.Errorf("line %d: invalid browser profile name %q in [%s]", n, bn, table)
				}
				browserName = bn
				if c.Share.Browsers == nil {
					c.Share.Browsers = map[string]BrowserProfile{}
				}
				if _, exists := c.Share.Browsers[browserName]; !exists {
					c.Share.Browsers[browserName] = BrowserProfile{Name: browserName, Line: n}
				}
			case strings.HasPrefix(table, "agents."):
				an := strings.TrimSpace(strings.TrimPrefix(table, "agents."))
				if !bareKey.MatchString(an) {
					return c, fmt.Errorf("line %d: invalid agent profile name %q in [%s]", n, an, table)
				}
				agentName = an
				if c.Agents == nil {
					c.Agents = map[string]AgentProfile{}
				}
				if _, exists := c.Agents[agentName]; !exists {
					c.Agents[agentName] = AgentProfile{Name: agentName, Line: n}
				}
			default:
				return c, fmt.Errorf("line %d: unknown table [%s]. The tables are [keys], [gate], [voice], [share], [share.browsers.<name>], and [agents.<name>]", n, table)
			}
			continue
		}
		name, rest, ok := strings.Cut(s, "=")
		name = strings.TrimSpace(name)
		if !ok || !bareKey.MatchString(name) {
			return c, fmt.Errorf(`line %d: write a setting as name = "value"`, n)
		}
		if prev, ok := seen[table+"."+name]; ok {
			return c, fmt.Errorf("line %d: %s is already set on line %d", n, name, prev)
		}
		seen[table+"."+name] = n
		rest = strings.TrimSpace(rest)
		if table == "keys" {
			vals, err := values(rest)
			if err != nil {
				return c, fmt.Errorf("line %d: %s: %v", n, name, err)
			}
			c.Keys = append(c.Keys, Binding{Action: name, Keys: vals, Line: n})
			continue
		}
		if table == "gate" {
			if err := c.Gate.set(name, rest); err != nil {
				return c, fmt.Errorf("line %d: %s", n, err)
			}
			continue
		}
		if table == "voice" {
			if err := c.Voice.set(name, rest); err != nil {
				return c, fmt.Errorf("line %d: %s", n, err)
			}
			continue
		}
		if table == "share" {
			if err := c.Share.set(name, rest); err != nil {
				return c, fmt.Errorf("line %d: %s", n, err)
			}
			continue
		}
		if browserName != "" {
			bp := c.Share.Browsers[browserName]
			if err := bp.set(name, rest); err != nil {
				return c, fmt.Errorf("line %d: %s", n, err)
			}
			c.Share.Browsers[browserName] = bp
			continue
		}
		if agentName != "" {
			ap := c.Agents[agentName]
			if err := ap.set(name, rest); err != nil {
				return c, fmt.Errorf("line %d: %s", n, err)
			}
			c.Agents[agentName] = ap
			continue
		}
		if err := c.set(name, rest); err != nil {
			return c, fmt.Errorf("line %d: %s", n, err)
		}
	}
	return c, nil
}

// set stores one setting from before the first table.
func (c *Config) set(name, raw string) error {
	flag := func(p **bool) error {
		v, rest, ok := boolean(raw)
		if !ok || !isComment(rest) {
			return fmt.Errorf("%s: write true or false", name)
		}
		*p = &v
		return nil
	}
	switch name {
	case "all":
		return flag(&c.All)
	case "signs":
		return flag(&c.Signs)
	case "splits":
		return flag(&c.Splits)
	case "hide_done":
		return flag(&c.HideDone)
	case "since", "editor":
		if raw == "" {
			return fmt.Errorf("%s: the value is missing", name)
		}
		v, rest, err := str(raw)
		switch {
		case err != nil:
			return fmt.Errorf("%s: %v", name, err)
		case !isComment(rest):
			return fmt.Errorf("%s: there is text after the value", name)
		}
		if name == "editor" {
			c.Editor = v
			return nil
		}
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			return fmt.Errorf(`since: write a duration such as "30m" or "6h"`)
		}
		c.Since = &d
		return nil
	}
	return fmt.Errorf("unknown setting %q. The settings are %s, and the [keys] and [agents.<name>] tables", name, strings.Join(settings, ", "))
}

var agentSettings = []string{
	"command", "args", "log_parser", "paste", "submit", "interrupt",
	"approve_yes", "approve_no", "resume_command",
	"install_linux", "install_darwin", "install_windows",
	"verified", "verified_version", "verified_os",
}

// set stores one setting in an [agents.<name>] table.
func (p *AgentProfile) set(name, raw string) error {
	setStr := func(dst **string) error {
		if raw == "" {
			return fmt.Errorf("%s: the value is missing", name)
		}
		v, rest, err := str(raw)
		if err != nil {
			return fmt.Errorf("%s: %v", name, err)
		}
		if !isComment(rest) {
			return fmt.Errorf("%s: there is text after the value", name)
		}
		*dst = &v
		return nil
	}
	switch name {
	case "command":
		return setStr(&p.Command)
	case "args":
		if raw == "" {
			return fmt.Errorf("args: the value is missing")
		}
		if raw[0] != '[' {
			return fmt.Errorf(`args: write an array of strings, for example ["--flag"]`)
		}
		vals, err := values(raw)
		if err != nil {
			return fmt.Errorf("args: %v", err)
		}
		p.Args = &vals
		return nil
	case "log_parser":
		return setStr(&p.LogParser)
	case "paste":
		return setStr(&p.Paste)
	case "submit":
		return setStr(&p.Submit)
	case "interrupt":
		return setStr(&p.Interrupt)
	case "approve_yes":
		return setStr(&p.ApproveYes)
	case "approve_no":
		return setStr(&p.ApproveNo)
	case "resume_command":
		return setStr(&p.ResumeCommand)
	case "install_linux":
		return setStr(&p.InstallLinux)
	case "install_darwin":
		return setStr(&p.InstallDarwin)
	case "install_windows":
		return setStr(&p.InstallWindows)
	case "verified":
		v, rest, ok := boolean(raw)
		if !ok || !isComment(rest) {
			return fmt.Errorf("verified: write true or false")
		}
		p.Verified = &v
		return nil
	case "verified_version":
		return setStr(&p.VerifiedVersion)
	case "verified_os":
		return setStr(&p.VerifiedOS)
	}
	return fmt.Errorf("unknown agent profile setting %q. The settings are %s", name, strings.Join(agentSettings, ", "))
}

var gateSettings = []string{"countdown", "keywords"}

func (g *GateConfig) set(name, raw string) error {
	switch name {
	case "countdown":
		if raw == "" {
			return fmt.Errorf("countdown: the value is missing")
		}
		v, rest, err := str(raw)
		if err != nil {
			return fmt.Errorf("countdown: %v", err)
		}
		if !isComment(rest) {
			return fmt.Errorf("countdown: there is text after the value")
		}
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			return fmt.Errorf(`countdown: write a positive duration such as "5s" or "10s"`)
		}
		g.Countdown = &d
		return nil
	case "keywords":
		if raw == "" {
			return fmt.Errorf("keywords: the value is missing")
		}
		if raw[0] != '[' {
			return fmt.Errorf(`keywords: write an array of strings, for example ["delete", "deploy"]`)
		}
		vals, err := values(raw)
		if err != nil {
			return fmt.Errorf("keywords: %v", err)
		}
		g.Keywords = &vals
		return nil
	}
	return fmt.Errorf("unknown gate setting %q. The settings are %s", name, strings.Join(gateSettings, ", "))
}

var voiceSettings = []string{"stt_url", "model", "language", "device", "allow_remote", "api_key_env"}

func (v *VoiceConfig) set(name, raw string) error {
	setStr := func(dst **string) error {
		if raw == "" {
			return fmt.Errorf("%s: the value is missing", name)
		}
		val, rest, err := str(raw)
		if err != nil {
			return fmt.Errorf("%s: %v", name, err)
		}
		if !isComment(rest) {
			return fmt.Errorf("%s: there is text after the value", name)
		}
		*dst = &val
		return nil
	}
	switch name {
	case "stt_url":
		return setStr(&v.STTURL)
	case "model":
		return setStr(&v.Model)
	case "language":
		return setStr(&v.Language)
	case "device":
		return setStr(&v.Device)
	case "api_key_env":
		return setStr(&v.APIKeyEnv)
	case "allow_remote":
		b, rest, ok := boolean(raw)
		if !ok || !isComment(rest) {
			return fmt.Errorf("allow_remote: write true or false")
		}
		v.AllowRemote = &b
		return nil
	}
	return fmt.Errorf("unknown voice setting %q. The settings are %s", name, strings.Join(voiceSettings, ", "))
}

var shareSettings = []string{"target", "via", "read_only", "port", "cdp_url"}

func (sh *ShareConfig) set(name, raw string) error {
	setStr := func(dst **string) error {
		if raw == "" {
			return fmt.Errorf("%s: the value is missing", name)
		}
		val, rest, err := str(raw)
		if err != nil {
			return fmt.Errorf("%s: %v", name, err)
		}
		if !isComment(rest) {
			return fmt.Errorf("%s: there is text after the value", name)
		}
		*dst = &val
		return nil
	}
	switch name {
	case "target":
		return setStr(&sh.Target)
	case "via":
		return setStr(&sh.Via)
	case "cdp_url":
		return setStr(&sh.CDPURL)
	case "read_only":
		b, rest, ok := boolean(raw)
		if !ok || !isComment(rest) {
			return fmt.Errorf("read_only: write true or false")
		}
		sh.ReadOnly = &b
		return nil
	case "port":
		parts := strings.Fields(raw)
		if len(parts) == 0 {
			return fmt.Errorf("port: the value is missing")
		}
		n, err := strconv.Atoi(parts[0])
		if err != nil || n < 0 || n > 65535 {
			return fmt.Errorf("port: write an integer between 0 and 65535")
		}
		rest := strings.TrimSpace(raw[len(parts[0]):])
		if !isComment(rest) {
			return fmt.Errorf("port: there is text after the value")
		}
		sh.Port = &n
		return nil
	}
	return fmt.Errorf("unknown share setting %q. The settings are %s", name, strings.Join(shareSettings, ", "))
}

var browserSettings = []string{"command", "args", "protocol"}

func (bp *BrowserProfile) set(name, raw string) error {
	setStr := func(dst **string) error {
		if raw == "" {
			return fmt.Errorf("%s: the value is missing", name)
		}
		val, rest, err := str(raw)
		if err != nil {
			return fmt.Errorf("%s: %v", name, err)
		}
		if !isComment(rest) {
			return fmt.Errorf("%s: there is text after the value", name)
		}
		*dst = &val
		return nil
	}
	switch name {
	case "command":
		return setStr(&bp.Command)
	case "protocol":
		return setStr(&bp.Protocol)
	case "args":
		if raw == "" {
			return fmt.Errorf("args: the value is missing")
		}
		if raw[0] != '[' {
			return fmt.Errorf(`args: write an array of strings, for example ["--flag"]`)
		}
		vals, err := values(raw)
		if err != nil {
			return fmt.Errorf("args: %v", err)
		}
		bp.Args = &vals
		return nil
	}
	return fmt.Errorf("unknown browser setting %q. The settings are %s", name, strings.Join(browserSettings, ", "))
}

// boolean reads true or false at the start of s and returns the rest of s.
func boolean(s string) (bool, string, bool) {
	for _, w := range []string{"true", "false"} {
		if strings.HasPrefix(s, w) {
			rest := s[len(w):]
			if rest == "" || rest[0] == ' ' || rest[0] == '\t' || rest[0] == '#' {
				return w == "true", rest, true
			}
		}
	}
	return false, s, false
}

// values reads a string, or an array of strings on one line, and the
// comment after it.
func values(s string) ([]string, error) {
	if s == "" {
		return nil, errors.New("the value is missing")
	}
	if s[0] != '[' {
		v, rest, err := str(s)
		if err != nil {
			return nil, err
		}
		if !isComment(rest) {
			return nil, errors.New("there is text after the value")
		}
		return []string{v}, nil
	}
	out := []string{}
	s = strings.TrimSpace(s[1:])
	for {
		if s == "" {
			return nil, errors.New("the array has no closing ]")
		}
		if s[0] == ']' {
			break
		}
		v, rest, err := str(s)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
		s = strings.TrimSpace(rest)
		if s != "" && s[0] == ',' {
			s = strings.TrimSpace(s[1:])
			continue
		}
		if s == "" {
			return nil, errors.New("the array has no closing ]")
		}
		if s[0] != ']' {
			return nil, errors.New("put a comma between the values of the array")
		}
	}
	if !isComment(s[1:]) {
		return nil, errors.New("there is text after the value")
	}
	return out, nil
}

// str reads one quoted string at the start of s and returns the rest of s.
func str(s string) (string, string, error) {
	switch s[0] {
	case '\'':
		end := strings.IndexByte(s[1:], '\'')
		if end < 0 {
			return "", "", errors.New("the string has no closing quote")
		}
		return s[1 : 1+end], s[2+end:], nil
	case '"':
		for i := 1; i < len(s); i++ {
			switch s[i] {
			case '\\':
				i++
			case '"':
				v, err := strconv.Unquote(s[:i+1])
				if err != nil {
					return "", "", errors.New("the string has an escape that is not valid")
				}
				return v, s[i+1:], nil
			}
		}
		return "", "", errors.New("the string has no closing quote")
	}
	return "", "", errors.New(`put the value in quotes, for example "n"`)
}

func isComment(s string) bool {
	s = strings.TrimSpace(s)
	return s == "" || s[0] == '#'
}

// SplitCommand splits a command line, such as the editor setting, into
// words. It reads single quotes, double quotes and backslash escapes as a
// shell does. It does not expand variables.
func SplitCommand(s string) []string {
	var words []string
	var w []rune
	started := false
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		switch {
		case r == '\'':
			started = true
			for i++; i < len(rs) && rs[i] != '\''; i++ {
				w = append(w, rs[i])
			}
		case r == '"':
			started = true
			for i++; i < len(rs) && rs[i] != '"'; i++ {
				// In double quotes, a backslash escapes only a quote or a
				// backslash.
				if rs[i] == '\\' && i+1 < len(rs) && (rs[i+1] == '"' || rs[i+1] == '\\') {
					i++
				}
				w = append(w, rs[i])
			}
		case r == '\\' && i+1 < len(rs):
			started = true
			i++
			w = append(w, rs[i])
		case unicode.IsSpace(r):
			if started {
				words = append(words, string(w))
				w, started = w[:0], false
			}
		default:
			started = true
			w = append(w, r)
		}
	}
	if started {
		words = append(words, string(w))
	}
	return words
}
