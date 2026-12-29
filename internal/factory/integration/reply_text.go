package integration

import (
	"net/url"
	"regexp"
	"strings"
	"unicode"
)

// maxAgentReplyRunes bounds what an agent may say outside AEGIS at once.
const maxAgentReplyRunes = 500

var (
	replyLink    = regexp.MustCompile(`(?i)[a-z][a-z0-9+.-]*://\S*|www\.\S+`)
	replyEscape  = regexp.MustCompile(`\\+([^\pL\pN\s])`)
	replyMention = regexp.MustCompile(`(^|[^\pL\pN])@+`)
	replyEntity  = regexp.MustCompile(`&([#\pL])`)
)

// AgentReplyText prepares the words of an agent for a place outside AEGIS,
// where they may be public: one short line of plain text that notifies nobody,
// loads nothing and links nowhere but to github.com.
func AgentReplyText(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		}
		if unicode.In(r, unicode.C) { // control and invisible characters
			return -1
		}
		return r
	}, s)
	// One line: no headings, commands of other bots, or link definitions.
	s = strings.Join(strings.Fields(s), " ")
	cut := false
	if r := []rune(s); len(r) > maxAgentReplyRunes {
		s, cut = string(r[:maxAgentReplyRunes]), true
	}
	// Written as an entity or with a backslash, a character still counts.
	s = replyEntity.ReplaceAllString(s, "&amp;$1")
	s = replyEscape.ReplaceAllString(s, "$1")
	// HTML, and <!channel> and <url|text> of Slack.
	s = strings.NewReplacer("<", "‹", ">", "›", "](", "] (", "][", "] [").Replace(s)
	s = replyLink.ReplaceAllStringFunc(s, func(link string) string {
		u, err := url.Parse(link)
		if err != nil || u.Scheme != "https" || u.User != nil || !strings.EqualFold(u.Host, "github.com") || strings.Contains(link[8:], "://") || strings.Contains(strings.ToLower(link), "www.") {
			return "[link removed]"
		}
		return link
	})
	s = replyMention.ReplaceAllString(s, "$1")
	if cut {
		s += " … (cut)"
	}
	return s
}
