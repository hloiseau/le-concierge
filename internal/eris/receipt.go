package eris

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf16"
)

// Keep links, Discord references and rows of private catalog data out of the
// writing request. Put their exact application values back after generation.
var receiptData = regexp.MustCompile(`(?m)^(?:• |- |[0-9]+[.)] )[^\n]*(?:\n(?:• |- |[0-9]+[.)] )[^\n]*)*|<https?://[^<>\s]+>|https?://[^\s<>)]+|<(?:[@#][!&]?[0-9]+|t:[0-9]+(?::[a-zA-Z])?)>`)
var receiptSlot = regexp.MustCompile(`⟦[0-9]+⟧`)

func (c *Chat) WriteReceipt(ctx context.Context, operation, facts string) (string, error) {
	if strings.TrimSpace(facts) == "" {
		return "", ErrUnavailable
	}
	facts = strings.NewReplacer("⟦", "［", "⟧", "］").Replace(facts)
	values := make(map[string]string)
	masked := receiptData.ReplaceAllStringFunc(facts, func(value string) string {
		key := fmt.Sprintf("⟦%d⟧", len(values)+1)
		values[key] = value
		return key
	})
	const format = "Reformule les phrases du service. Chaque repère ⟦n⟧ représente un lien ou une donnée vérifiée. Replace-le exactement une fois à l’endroit approprié. N’ajoute ni URL ni mention."
	text, err := c.explain(ctx, operation, map[string]string{"verified_application_result": masked}, format, 1950)
	if err != nil {
		return "", err
	}
	if strings.Contains(text, "://") || strings.Contains(text, "<@") || strings.Contains(text, "@everyone") || strings.Contains(text, "@here") || strings.Contains(text, "<#") || strings.Contains(text, "<t:") {
		return "", ErrUnavailable
	}
	valid := true
	seen := map[string]bool{}
	text = receiptSlot.ReplaceAllStringFunc(text, func(key string) string {
		value, ok := values[key]
		if !ok || seen[key] {
			valid = false
		}
		seen[key] = true
		return value
	})
	if !valid || len(seen) != len(values) || len(utf16.Encode([]rune(text))) > 2000 {
		return "", ErrUnavailable
	}
	return text, nil
}
