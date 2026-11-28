package discordchannels

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// Only a direct, single instruction from the Discord author can start a mutation.
// Media, quoted messages, model output and remembered conversation never enter this parser.
var (
	politeRequest = regexp.MustCompile(`(?i)^(?:(?:peux[- ]tu|pourrais[- ]tu|est-ce que tu peux|merci de)\s+)`)

	createCommand = regexp.MustCompile(`(?i)^(?:crée|créez|créer|cree|creer) (?:le |un )?salon\s+#?([\p{L}\p{N}_-]+)(?:\s+(?:pour|avec|et (?:rattache|associe)-le au)\s+(?:le |un )?centre(?: d['’]intérêt)?\s+(.+))?$`)
	renameCommand = regexp.MustCompile(`(?i)^(?:renomme|renommez|renommer)\s+(?:le salon\s+)?<#([0-9]+)>\s+en\s+#?([\p{L}\p{N}_-]+)$`)
	attachCommand = regexp.MustCompile(`(?i)^(?:rattache|rattachez|rattacher|associe|associer)\s+(?:le salon\s+)?<#([0-9]+)>\s+au centre(?: d['’]intérêt)?\s+(.+)$`)
)

func Parse(message string) (Request, bool) {
	message = strings.TrimLeft(strings.TrimSpace(message), ",: ")
	if politeRequest.MatchString(message) {
		message = strings.TrimSpace(strings.TrimSuffix(politeRequest.ReplaceAllString(message, ""), "?"))
	}
	if utf8.RuneCountInString(message) > 500 || strings.ContainsAny(message, "\n\r") {
		return Request{}, false
	}
	label := func(s string) string { return strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(s, "«"), "»")) }
	var r Request
	if m := createCommand.FindStringSubmatch(message); m != nil {
		r = Request{Operation: "creer", Name: m[1], Interest: label(m[2])}
	} else if m := renameCommand.FindStringSubmatch(message); m != nil {
		r = Request{Operation: "renommer", Channel: m[1], Name: m[2]}
	} else if m := attachCommand.FindStringSubmatch(message); m != nil {
		r = Request{Operation: "rattacher", Channel: m[1], Interest: label(m[2])}
	}
	return r, r.valid()
}
