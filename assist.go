package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
)

var (
	reAssistMarkdownBold   = regexp.MustCompile(`\*\*([^\*]+)\*\*`)
	reAssistMarkdownItalic = regexp.MustCompile(`__([^_]+)__`)
	reAssistMarkdownHeader = regexp.MustCompile(`(?m)^#{1,6}\s+`)
	reAssistMarkdownBullet = regexp.MustCompile(`(?m)^[\*\-]\s+`)
	reAssistMultiNewline   = regexp.MustCompile(`\n{2,}`)
)

type AssistRequest struct {
	Text           string `json:"text"`
	User           string `json:"user"`
	ConversationID string `json:"conversation_id"`
	Language       string `json:"language"`
}

func cleanTextForAssistSpeech(text string) string {
	clean := strings.TrimSpace(reTranscricao.ReplaceAllString(text, ""))
	clean = reAssistMarkdownBold.ReplaceAllString(clean, "$1")
	clean = reAssistMarkdownItalic.ReplaceAllString(clean, "$1")
	clean = strings.ReplaceAll(clean, "`", "")
	clean = reAssistMarkdownHeader.ReplaceAllString(clean, "")
	clean = reAssistMarkdownBullet.ReplaceAllString(clean, "")
	clean = reAssistMultiNewline.ReplaceAllString(clean, ". ")
	clean = strings.ReplaceAll(clean, "\r\n", " ")
	clean = strings.ReplaceAll(clean, "\n", " ")
	clean = strings.Join(strings.Fields(clean), " ")
	return strings.TrimSpace(clean)
}

func handleAssist(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req AssistRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "JSON inválido", http.StatusBadRequest)
		return
	}

	text := strings.TrimSpace(req.Text)
	if text == "" {
		http.Error(w, "Campo 'text' vazio", http.StatusBadRequest)
		return
	}

	settingsMu.RLock()
	chatID := strings.TrimSpace(settings.AdminChatID)
	settingsMu.RUnlock()
	if chatID == "" {
		chatID = "assist"
	}

	userName := strings.TrimSpace(req.User)
	if userName == "" {
		userName = "Jhonatan"
	}

	res, err := callGeminiAI(chatID, userName, "[Via HA Assist] "+text, nil)
	if err != nil {
		addLog("WARN", fmt.Sprintf("Erro no HA Assist: %v", err))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"status": "error",
			"error":  err.Error(),
		})
		return
	}

	speech := cleanTextForAssistSpeech(res.SpokenText)
	if speech == "" {
		speech = "Pronto!"
	}

	saveConversationRecord(chatID, userName, "Assist", text, speech, res.ModelUsed, res.TokensUsed)
	addLog("VOICE", fmt.Sprintf("Assist [%s] (%s): %s -> %s", userName, res.ModelUsed, text, speech))

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"status":          "ok",
		"speech":          speech,
		"model":           res.ModelUsed,
		"tokens":          res.TokensUsed,
		"conversation_id": req.ConversationID,
	})
}
