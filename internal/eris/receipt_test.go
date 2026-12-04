package eris

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestReceiptVoiceAndProtectedFacts(t *testing.T) {
	const facts = "Un départ est estimé.\n• Film privé\nhttps://local.example/secret\n<#314159>"
	for _, v2 := range []bool{false, true} {
		for _, draft := range []string{"à vérifier avant demain 🫠\n⟦1⟧\n⟦2⟧ ⟦3⟧", "il manque un lien ⟦1⟧", "⟦1⟧ ⟦2⟧ ⟦3⟧ https://inventé.test", "⟦1⟧ ⟦2⟧ ⟦3⟧ ⟦1⟧"} {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					Messages []Message
					Tools    json.RawMessage
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
					return
				}
				if len(req.Tools) > 0 {
					t.Error("receipt generation obtained tools")
				}
				var system string
				for _, m := range req.Messages {
					if m.Role == "system" {
						system += m.Content + "\n"
					}
				}
				if strings.Count(system, CharacterPersona) != 1 {
					t.Error("selected voice is missing or duplicated")
				}
				input := req.Messages[len(req.Messages)-1].Content
				for _, private := range []string{"Film privé", "local.example", "314159"} {
					if strings.Contains(input, private) {
						t.Error("private value in writing request", private)
					}
				}
				body, _ := json.Marshal(map[string]string{"text": draft})
				_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: string(body)}}}})
			}))
			c := New(s.URL, "", "test")
			c.V2 = v2
			text, err := c.WriteReceipt(context.Background(), "départs", facts)
			s.Close()
			if strings.HasPrefix(draft, "à vérifier") {
				if err != nil || text != "à vérifier avant demain 🫠\n• Film privé\nhttps://local.example/secret <#314159>" {
					t.Errorf("restored reply: %q, %v", text, err)
				}
			} else if err == nil || text != "" {
				t.Errorf("unverified draft delivered: %q", text)
			}
		}
	}
}
