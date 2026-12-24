package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

type AskRequest struct {
	Question       string `json:"question"`
	User           string `json:"user"`
	SendTelegram   bool   `json:"send_telegram"`
	TelegramTarget string `json:"telegram_target"`
}

func cleanBandAnswer(full string) string {
	clean := reTranscricao.ReplaceAllString(full, "")
	clean = stripHTMLTags(clean)
	clean = strings.NewReplacer("**", "", "__", "", "`", "").Replace(clean)
	return strings.TrimSpace(clean)
}

func handleAsk(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"error":   "Method not allowed",
		})
		return
	}

	var req AskRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"error":   "Invalid JSON payload",
		})
		return
	}

	question := strings.TrimSpace(req.Question)
	if question == "" {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"error":   "Question is empty",
		})
		return
	}

	user := strings.TrimSpace(req.User)
	if user == "" {
		user = "Jhonatan"
	}

	settingsMu.RLock()
	chatID := strings.TrimSpace(settings.AdminChatID)
	settingsMu.RUnlock()
	if chatID == "" {
		chatID = "zepp_band"
	}

	aiRes, err := callGeminiAI(chatID, user, question, nil)
	if err != nil {
		addLog("WARN", fmt.Sprintf("Erro IA Gemini (pulseira): %v", err))
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"error":   err.Error(),
		})
		return
	}

	reply := processGeminiActions(aiRes.SpokenText)
	reply, summary, changed := processThorGeminiReplySplit(reply, user)
	if summary == "" && (aiRes.ThorChanged || changed) {
		summary = buildThorSummaryBlock()
	}
	if actionReply, handled := tryControlDevice(reply); handled {
		reply = actionReply
	}

	full := reply
	if summary != "" {
		if full != "" {
			full = full + "\n\n" + summary
		} else {
			full = summary
		}
	}

	plain := cleanBandAnswer(full)

	telegramSent := false
	telegramError := ""
	if req.SendTelegram {
		target := strings.TrimSpace(req.TelegramTarget)
		if target == "" {
			target = user
		}
		sentTo, tgErr := sendNotificationToTargets(target, full)
		if tgErr != nil {
			telegramError = tgErr.Error()
			addLog("WARN", fmt.Sprintf("Falha ao enviar resposta da pulseira ao Telegram: %v", tgErr))
		} else if len(sentTo) > 0 {
			telegramSent = true
		} else {
			telegramError = "Nenhum destinatario encontrado"
		}
	}

	saveConversationRecord(chatID, user, "pulseira", question, full, aiRes.ModelUsed, aiRes.TokensUsed)
	addLog("IA", fmt.Sprintf("Resposta pulseira para [%s]: %s", user, plain))

	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"success":        true,
		"answer":         plain,
		"model":          aiRes.ModelUsed,
		"telegram_sent":  telegramSent,
		"telegram_error": telegramError,
	})
}
