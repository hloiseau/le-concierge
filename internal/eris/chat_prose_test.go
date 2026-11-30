package eris

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestChatRemovesOrphanedEnvelopeButPreservesExamples(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{`Le fichier attend sa vérification."}`, "Le fichier attend sa vérification."},
		{`{"action":"chat","text":"L’import est confirmé.\"}"}`, "L’import est confirmé."},
		{`Exemple de réponse : {"etat":"pret"}`, `Exemple de réponse : {"etat":"pret"}`},
		{`{"action":"chat","text":"Réponse valide."}`, "Réponse valide."},
		{`{"action":"chat","text":`, ""},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": Message{Role: "assistant", Content: tc.raw}}}})
			}))
			defer model.Close()
			c := New(model.URL, "fixture", "model")
			c.V2 = true
			encoded, _, err := c.agentReply(context.Background(), []Message{{Role: "user", Content: "Où en est le fichier ?"}}, nil)
			if tc.want == "" {
				if err == nil || encoded != "" {
					t.Fatal("malformed reply leaked", encoded)
				}
				return
			}
			var action struct{ Action, Text string }
			if err != nil || json.Unmarshal([]byte(encoded), &action) != nil || action.Action != "chat" || action.Text != tc.want {
				t.Fatal(encoded, err)
			}
		})
	}
}
