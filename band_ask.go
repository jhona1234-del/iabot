package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"time"
)

type AskRequest struct {
	Question       string `json:"question"`
	User           string `json:"user"`
	SendTelegram   bool   `json:"send_telegram"`
	TelegramTarget string `json:"telegram_target"`
	Action         string `json:"action"`
	Format         string `json:"format"`
	Content        string `json:"content"`
	Filename       string `json:"filename"`
}

func cleanBandAnswer(full string) string {
	clean := reTranscricao.ReplaceAllString(full, "")
	clean = stripHTMLTags(clean)
	clean = strings.NewReplacer("**", "", "__", "", "`", "").Replace(clean)
	return strings.TrimSpace(clean)
}

func sendTelegramDocument(token, chatID, filename string, data []byte, caption string) error {
	var b bytes.Buffer
	w := multipart.NewWriter(&b)

	_ = w.WriteField("chat_id", chatID)
	if caption != "" {
		_ = w.WriteField("caption", caption)
	}

	part, err := w.CreateFormFile("document", filename)
	if err != nil {
		return err
	}
	if _, err := part.Write(data); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}

	url := fmt.Sprintf("https://api.telegram.org/bot%s/sendDocument", token)
	req, err := http.NewRequest("POST", url, &b)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", w.FormDataContentType())

	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBytes, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("telegram document status %d: %s", resp.StatusCode, string(respBytes))
	}

	settingsMu.Lock()
	settings.MessagesSent++
	settingsMu.Unlock()
	return nil
}

func sendDocumentToTargets(target, filename string, data []byte, caption string) ([]string, error) {
	settingsMu.RLock()
	token := settings.TelegramBotToken
	adminChatID := settings.AdminChatID
	users := settings.TelegramUsers
	settingsMu.RUnlock()

	if token == "" {
		return nil, fmt.Errorf("token do Telegram nao configurado")
	}

	targetClean := strings.ToLower(strings.TrimSpace(target))
	var targets []string

	if targetClean == "" || targetClean == "todos" || targetClean == "all" {
		for cid, u := range users {
			if u.Status == "admin" || u.Status == "allowed" {
				targets = append(targets, cid)
			}
		}
		if len(targets) == 0 && adminChatID != "" {
			targets = append(targets, adminChatID)
		}
	} else if targetClean == "admin" {
		if adminChatID != "" {
			targets = append(targets, adminChatID)
		}
	} else {
		for cid, u := range users {
			if (u.Status == "admin" || u.Status == "allowed") && (strings.EqualFold(u.Name, targetClean) || strings.EqualFold(u.Username, targetClean) || cid == targetClean) {
				targets = append(targets, cid)
			}
		}
		if len(targets) == 0 && adminChatID != "" {
			targets = append(targets, adminChatID)
		}
	}

	var sent []string
	var lastErr error
	for _, cid := range targets {
		if err := sendTelegramDocument(token, cid, filename, data, caption); err != nil {
			lastErr = err
		} else {
			sent = append(sent, cid)
		}
	}
	if len(sent) == 0 && lastErr != nil {
		return nil, lastErr
	}
	return sent, nil
}

func exportBandLogsResponse(w http.ResponseWriter, format, filename, content, target string) {
	w.Header().Set("Content-Type", "application/json")
	if strings.TrimSpace(content) == "" {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"error":   "Content is empty",
		})
		return
	}

	ext := "log"
	if strings.EqualFold(strings.TrimSpace(format), "json") {
		ext = "json"
	}
	name := strings.TrimSpace(filename)
	if name == "" {
		name = fmt.Sprintf("ha-pulse-%s.%s", time.Now().Format("20060102-150405"), ext)
	}

	sent, err := sendDocumentToTargets(target, name, []byte(content), "Logs HA Pulse (Band 7)")
	if err != nil {
		addLog("WARN", fmt.Sprintf("Falha ao enviar arquivo de log (%s): %v", name, err))
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"error":   err.Error(),
		})
		return
	}
	if len(sent) == 0 {
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"success": false,
			"error":   "Nenhum destinatario Telegram configurado",
		})
		return
	}

	addLog("INFO", fmt.Sprintf("Logs HA Pulse enviados como arquivo %s para %v", name, sent))
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"success":  true,
		"sent_to":  sent,
		"filename": name,
	})
}

func handleBandLogs(w http.ResponseWriter, r *http.Request) {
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

	target := strings.TrimSpace(req.TelegramTarget)
	if target == "" {
		target = strings.TrimSpace(req.User)
	}
	exportBandLogsResponse(w, req.Format, req.Filename, req.Content, target)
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

	if strings.EqualFold(strings.TrimSpace(req.Action), "export_logs") {
		target := strings.TrimSpace(req.TelegramTarget)
		if target == "" {
			target = strings.TrimSpace(req.User)
		}
		exportBandLogsResponse(w, req.Format, req.Filename, req.Content, target)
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
