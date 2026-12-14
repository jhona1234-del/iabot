package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

var (
	antigravityStatePath = "/data/antigravity_state.json"
	antigravityMu        sync.RWMutex
	antigravityState     = AntigravityState{
		Status: "Aguardando",
	}
)

type AntigravityTokenStats struct {
	Input         int64 `json:"input"`
	Output        int64 `json:"output"`
	CacheRead     int64 `json:"cache_read"`
	Total         int64 `json:"total"`
	Conversations int   `json:"conversations,omitempty"`
}

type AntigravityEvent struct {
	Event             string                `json:"event"`
	ConversationID    string                `json:"conversation_id"`
	Project           string                `json:"project"`
	Model             string                `json:"model"`
	TerminationReason string                `json:"termination_reason"`
	FullyIdle         bool                  `json:"fully_idle"`
	Error             string                `json:"error"`
	LastUserInput     string                `json:"last_user_input"`
	LastReply         string                `json:"last_reply"`
	TurnTokens        AntigravityTokenStats `json:"turn_tokens"`
	SessionTokens     AntigravityTokenStats `json:"session_tokens"`
	TodayTokens       AntigravityTokenStats `json:"today_tokens"`
	StepCount         int                   `json:"step_count"`
	Notify            bool                  `json:"notify"`
}

type AntigravityState struct {
	Status              string                `json:"status"`
	Project             string                `json:"project"`
	Model               string                `json:"model"`
	ConversationID      string                `json:"conversation_id"`
	TerminationReason   string                `json:"termination_reason"`
	LastTask            string                `json:"last_task"`
	LastResult          string                `json:"last_result"`
	UpdatedAt           string                `json:"updated_at"`
	UpdatedDateBRT      string                `json:"updated_date_brt"`
	TurnTokens          AntigravityTokenStats `json:"turn_tokens"`
	SessionTokens       AntigravityTokenStats `json:"session_tokens"`
	TodayTokens         AntigravityTokenStats `json:"today_tokens"`
	TasksToday          int                   `json:"tasks_today"`
	LastCompletedConvID string                `json:"last_completed_conv_id"`
	LastCompletedStep   int                   `json:"last_completed_step"`
	LastNotifiedConvID  string                `json:"last_notified_conv_id"`
	LastNotifiedStep    int                   `json:"last_notified_step"`
}

func nowBRT() time.Time {
	return time.Now().In(time.FixedZone("BRT", -3*3600))
}

func truncateRunes(s string, maxLen int) string {
	s = strings.TrimSpace(strings.Join(strings.Fields(s), " "))
	if maxLen <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= maxLen {
		return s
	}
	return strings.TrimSpace(string(r[:maxLen-1])) + "…"
}

func formatCompactTokens(n int64) string {
	if n >= 1_000_000 {
		return fmt.Sprintf("%.2fM", float64(n)/1_000_000.0)
	}
	if n >= 1_000 {
		return fmt.Sprintf("%.1fk", float64(n)/1_000.0)
	}
	return fmt.Sprintf("%d", n)
}

func deriveAntigravityStatus(ev AntigravityEvent) string {
	reason := strings.ToUpper(strings.TrimSpace(ev.TerminationReason))
	evName := strings.ToLower(strings.TrimSpace(ev.Event))
	if strings.TrimSpace(ev.Error) != "" || reason == "ERROR" || reason == "MAX_TOKEN_BUDGET_EXCEEDED" || reason == "MAX_INVOCATIONS" {
		return "Erro"
	}
	if evName == "session_start" || (evName == "stop" && !ev.FullyIdle && reason != "USER_CANCELED") {
		return "Em andamento"
	}
	return "Concluído"
}

func loadAntigravityState() {
	raw, err := os.ReadFile(antigravityStatePath)
	if err != nil {
		return
	}
	var loaded AntigravityState
	if err := json.Unmarshal(raw, &loaded); err != nil {
		return
	}
	if loaded.Status == "" {
		loaded.Status = "Aguardando"
	}
	antigravityMu.Lock()
	antigravityState = loaded
	antigravityMu.Unlock()
}

func saveAntigravityStateLocked() {
	dir := filepath.Dir(antigravityStatePath)
	if dir != "" && dir != "." {
		_ = os.MkdirAll(dir, 0755)
	}
	data, err := json.MarshalIndent(antigravityState, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(antigravityStatePath, data, 0644)
}

func formatAntigravityNotification(st AntigravityState, ev AntigravityEvent) string {
	header := "✅ <b>Antigravity concluiu tarefa</b>"
	if st.Status == "Erro" {
		header = "⚠️ <b>Antigravity encerrou com alerta</b>"
	}
	var sb strings.Builder
	sb.WriteString(header + "\n")
	if st.Project != "" {
		sb.WriteString(fmt.Sprintf("📂 <b>Projeto:</b> %s", st.Project))
		if st.Model != "" {
			sb.WriteString(fmt.Sprintf(" · <b>Modelo:</b> %s", st.Model))
		}
		sb.WriteString("\n")
	} else if st.Model != "" {
		sb.WriteString(fmt.Sprintf("🧠 <b>Modelo:</b> %s\n", st.Model))
	}
	if st.LastTask != "" {
		sb.WriteString(fmt.Sprintf("📝 <b>Tarefa:</b> %s\n", truncateRunes(st.LastTask, 140)))
	}
	if st.LastResult != "" {
		sb.WriteString(fmt.Sprintf("💬 <b>Resumo:</b> %s\n", truncateRunes(st.LastResult, 220)))
	}
	if strings.TrimSpace(ev.Error) != "" {
		sb.WriteString(fmt.Sprintf("❗ <b>Detalhe:</b> %s\n", truncateRunes(ev.Error, 160)))
	}
	sb.WriteString(fmt.Sprintf("🪙 <b>Turno:</b> %s novos (%s in / %s out) · %s cache\n",
		formatCompactTokens(st.TurnTokens.Total),
		formatCompactTokens(st.TurnTokens.Input),
		formatCompactTokens(st.TurnTokens.Output),
		formatCompactTokens(st.TurnTokens.CacheRead)))
	sb.WriteString(fmt.Sprintf("📊 <b>Hoje:</b> %s novos · %s cache (%d conv.)",
		formatCompactTokens(st.TodayTokens.Total),
		formatCompactTokens(st.TodayTokens.CacheRead),
		st.TodayTokens.Conversations))
	return sb.String()
}

func applyAntigravityEvent(ev AntigravityEvent) (AntigravityState, bool, string) {
	now := nowBRT()
	todayStr := now.Format("2006-01-02")
	status := deriveAntigravityStatus(ev)

	antigravityMu.Lock()
	defer antigravityMu.Unlock()

	if antigravityState.UpdatedDateBRT != todayStr {
		antigravityState.TasksToday = 0
		antigravityState.UpdatedDateBRT = todayStr
	}

	antigravityState.Status = status
	if p := strings.TrimSpace(ev.Project); p != "" {
		antigravityState.Project = p
	}
	if m := strings.TrimSpace(ev.Model); m != "" {
		antigravityState.Model = m
	}
	if cid := strings.TrimSpace(ev.ConversationID); cid != "" {
		antigravityState.ConversationID = cid
	}
	antigravityState.TerminationReason = strings.TrimSpace(ev.TerminationReason)
	if task := strings.TrimSpace(ev.LastUserInput); task != "" {
		antigravityState.LastTask = truncateRunes(task, 200)
	}
	if res := strings.TrimSpace(ev.LastReply); res != "" {
		antigravityState.LastResult = truncateRunes(res, 240)
	}
	antigravityState.UpdatedAt = now.Format(time.RFC3339)

	if ev.TurnTokens.Total > 0 || ev.TurnTokens.Input > 0 || ev.TurnTokens.CacheRead > 0 {
		antigravityState.TurnTokens = ev.TurnTokens
	}
	if ev.SessionTokens.Total > 0 || ev.SessionTokens.Input > 0 || ev.SessionTokens.CacheRead > 0 {
		antigravityState.SessionTokens = ev.SessionTokens
	}
	if ev.TodayTokens.Total > 0 || ev.TodayTokens.Input > 0 || ev.TodayTokens.CacheRead > 0 || ev.TodayTokens.Conversations > 0 {
		antigravityState.TodayTokens = ev.TodayTokens
	}

	evName := strings.ToLower(strings.TrimSpace(ev.Event))
	if evName == "stop" && ev.FullyIdle {
		if ev.ConversationID != antigravityState.LastCompletedConvID || ev.StepCount != antigravityState.LastCompletedStep {
			antigravityState.TasksToday++
			antigravityState.LastCompletedConvID = ev.ConversationID
			antigravityState.LastCompletedStep = ev.StepCount
		}
	}

	shouldNotify := false
	notifMsg := ""
	if ev.Notify && (ev.FullyIdle || status == "Erro") {
		dup := ev.ConversationID != "" &&
			ev.ConversationID == antigravityState.LastNotifiedConvID &&
			ev.StepCount == antigravityState.LastNotifiedStep
		if !dup {
			shouldNotify = true
			antigravityState.LastNotifiedConvID = ev.ConversationID
			antigravityState.LastNotifiedStep = ev.StepCount
			notifMsg = formatAntigravityNotification(antigravityState, ev)
		}
	}

	saveAntigravityStateLocked()
	snapshot := antigravityState
	return snapshot, shouldNotify, notifMsg
}

func buildAntigravityContext() string {
	antigravityMu.RLock()
	st := antigravityState
	antigravityMu.RUnlock()

	if st.UpdatedAt == "" && st.TodayTokens.Total == 0 && st.LastTask == "" {
		return "- Antigravity (AGY): aguardando primeiro registro de sessão/uso.\n"
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("- Antigravity (AGY): status=%s, projeto=%s, modelo=%s, tarefas_hoje=%d\n",
		st.Status, st.Project, st.Model, st.TasksToday))
	sb.WriteString(fmt.Sprintf("  Tokens hoje: %d novos (%d in / %d out), %d cache, %d conversas; turno atual: %d novos (%d cache)\n",
		st.TodayTokens.Total, st.TodayTokens.Input, st.TodayTokens.Output,
		st.TodayTokens.CacheRead, st.TodayTokens.Conversations,
		st.TurnTokens.Total, st.TurnTokens.CacheRead))
	if st.LastTask != "" {
		sb.WriteString(fmt.Sprintf("  Última tarefa AGY: %s\n", st.LastTask))
	}
	return sb.String()
}

func updateAntigravitySensor() {
	token := os.Getenv("SUPERVISOR_TOKEN")
	if token == "" {
		return
	}

	antigravityMu.RLock()
	st := antigravityState
	antigravityMu.RUnlock()

	stateVal := st.Status
	if stateVal == "" {
		stateVal = "Aguardando"
	}

	body := map[string]interface{}{
		"state": stateVal,
		"attributes": map[string]interface{}{
			"friendly_name":        "Antigravity Status",
			"icon":                 "mdi:rocket-launch",
			"project":              st.Project,
			"model":                st.Model,
			"conversation_id":      st.ConversationID,
			"termination_reason":   st.TerminationReason,
			"last_task":            st.LastTask,
			"last_result":          st.LastResult,
			"updated_at":           st.UpdatedAt,
			"turn_total_tokens":    st.TurnTokens.Total,
			"turn_input_tokens":    st.TurnTokens.Input,
			"turn_output_tokens":   st.TurnTokens.Output,
			"turn_cache_tokens":    st.TurnTokens.CacheRead,
			"session_total_tokens": st.SessionTokens.Total,
			"session_cache_tokens": st.SessionTokens.CacheRead,
			"today_total_tokens":   st.TodayTokens.Total,
			"today_input_tokens":   st.TodayTokens.Input,
			"today_output_tokens":  st.TodayTokens.Output,
			"today_cache_tokens":   st.TodayTokens.CacheRead,
			"today_conversations":  st.TodayTokens.Conversations,
			"tasks_today":          st.TasksToday,
		},
	}

	payload, err := json.Marshal(body)
	if err != nil {
		return
	}
	req, err := http.NewRequest("POST", "http://supervisor/core/api/states/sensor.antigravity_status", bytes.NewBuffer(payload))
	if err != nil {
		return
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := httpClient.Do(req)
	if err == nil {
		_ = resp.Body.Close()
	}
}

func handleAntigravityEvent(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var ev AntigravityEvent
	if err := json.NewDecoder(r.Body).Decode(&ev); err != nil {
		http.Error(w, "JSON inválido", http.StatusBadRequest)
		return
	}

	st, shouldNotify, notifMsg := applyAntigravityEvent(ev)
	addLog("INFO", fmt.Sprintf("Antigravity [%s]: status=%s projeto=%s modelo=%s hoje=%s",
		ev.Event, st.Status, st.Project, st.Model, formatCompactTokens(st.TodayTokens.Total)))

	go updateAntigravitySensor()

	if shouldNotify && notifMsg != "" {
		go func(msg string) {
			// Sempre envia exclusivamente para o admin (Jhonatan), nunca para "todos" ou Claudia.
			if _, err := sendNotificationToTargets("admin", msg); err != nil {
				addLog("WARN", fmt.Sprintf("Erro ao notificar admin sobre Antigravity: %v", err))
			}
		}(notifMsg)
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"status":   "ok",
		"notified": shouldNotify,
		"state":    st,
	})
}

func handleAntigravityStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	antigravityMu.RLock()
	st := antigravityState
	antigravityMu.RUnlock()

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(st)
}
