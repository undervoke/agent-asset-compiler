package tool

import (
	"regexp"
	"strings"
)

// lead is what can precede the program of a simple command: assignments and
// the shell words that open a compound command.
var lead = regexp.MustCompile(`^(?:(?:[{!]|if|then|elif|else|while|until|do|time)\s+|[A-Za-z_]\w*=(?:'[^']*'|"[^"]*"|[^\s'"])*\s+)+`)

// commands splits a shell line into simple commands, including those inside
// subshells and substitutions. plain is false when the line can do more than
// its commands show, through a substitution, a redirection, an open quote or an
// assignment, which can change what a command runs.
func commands(line string) (list []string, plain bool) {
	s := splitter{plain: true}
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case s.quote == '\'' && c != '\'':
			s.current.WriteByte(c)
		case c == '\\' && i+1 < len(line):
			s.current.WriteString(line[i : i+2])
			i++
		case strings.HasPrefix(line[i:], "$("):
			s.plain = false
			s.cut()
			s.outer, s.quote = append(s.outer, s.quote), 0
			i++
		case c == '`':
			s.plain = false
			s.cut()
		case c == '\'' || c == '"':
			s.quoted(c)
		case s.quote == 0 && strings.IndexByte(";|&\n()", c) >= 0:
			s.cut()
			if n := len(s.outer); c == ')' && n > 0 {
				s.quote, s.outer = s.outer[n-1], s.outer[:n-1]
			}
		default:
			s.plain = s.plain && (s.quote != 0 || c != '<' && c != '>')
			s.current.WriteByte(c)
		}
	}
	s.cut()
	return s.list, s.plain && s.quote == 0
}

type splitter struct {
	list    []string
	plain   bool
	current strings.Builder
	quote   byte   // the open quote, or 0
	outer   []byte // the quote around each open $(
}

// cut ends the current simple command.
func (s *splitter) cut() {
	c := strings.TrimSpace(s.current.String())
	opening := lead.FindString(c)
	s.plain = s.plain && !strings.Contains(opening, "=")
	if c = c[len(opening):]; c != "" {
		s.list = append(s.list, strings.Join(strings.Fields(c), " "))
	}
	s.current.Reset()
}

// quoted opens or closes a quote; the other kind inside one is plain text.
func (s *splitter) quoted(c byte) {
	switch s.quote {
	case 0:
		s.quote = c
	case c:
		s.quote = 0
	}
	s.current.WriteByte(c)
}

// matches reports whether a Target.Command pattern covers a simple command.
func matches(pattern, command string) bool {
	if bare, ok := strings.CutSuffix(pattern, " *"); ok && bare == command && !strings.Contains(bare, "*") {
		return true
	}
	var literals []string
	for _, part := range strings.Split(pattern, "*") {
		literals = append(literals, regexp.QuoteMeta(part))
	}
	return regexp.MustCompile(`(?s)^` + strings.Join(literals, ".*") + `$`).MatchString(command)
}

// prefix returns the words of a pattern of the form "word word *", which is
// all that Codex and Antigravity rules can express.
func prefix(pattern string) (words []string, ok bool) {
	text, ok := strings.CutSuffix(pattern, " *")
	return strings.Fields(text), ok && !strings.ContainsAny(text, "*'\"\\$`;|&<>(){}")
}
