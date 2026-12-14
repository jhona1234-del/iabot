package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestCleanTextForAssistSpeech(t *testing.T) {
	in := "**Tudo certo!** [[TRANSCRICAO: teste]]\n### Resumo\n- Umidade: `42%`\n- __Thor__ comeu 50g.\n\nBoa noite!"
	got := cleanTextForAssistSpeech(in)
	if strings.Contains(got, "TRANSCRICAO") || strings.Contains(got, "**") || strings.Contains(got, "__") || strings.Contains(got, "`") || strings.Contains(got, "###") {
		t.Fatalf("markdown/tags not stripped: %q", got)
	}
	if !strings.Contains(got, "Tudo certo!") || !strings.Contains(got, "Umidade: 42%") || !strings.Contains(got, "Thor comeu 50g.") {
		t.Fatalf("expected content missing: %q", got)
	}
}

func TestAntigravityEventStateAndDedup(t *testing.T) {
	origPath := antigravityStatePath
	antigravityStatePath = filepath.Join(t.TempDir(), "ag_state.json")
	defer func() { antigravityStatePath = origPath }()

	antigravityMu.Lock()
	antigravityState = AntigravityState{Status: "Aguardando"}
	antigravityMu.Unlock()

	st1, notify1, _ := applyAntigravityEvent(AntigravityEvent{
		Event:          "session_start",
		ConversationID: "conv-1",
		Project:        "ha-p2p-tunnel-dev",
		Model:          "Gemini 4 Neon (High)",
		Notify:         true,
	})
	if st1.Status != "Em andamento" || notify1 {
		t.Fatalf("session_start got status=%q notify=%v, want Em andamento / false", st1.Status, notify1)
	}

	st2, notify2, msg2 := applyAntigravityEvent(AntigravityEvent{
		Event:             "stop",
		ConversationID:    "conv-1",
		Project:           "ha-p2p-tunnel-dev",
		Model:             "Gemini 4 Neon (High)",
		TerminationReason: "NO_TOOL_CALL",
		FullyIdle:         true,
		LastUserInput:     "Ativar Herbie Assist",
		LastReply:         "Tudo pronto!",
		StepCount:         12,
		TurnTokens:        AntigravityTokenStats{Input: 3000, Output: 500, CacheRead: 120000, Total: 3500},
		TodayTokens:       AntigravityTokenStats{Input: 10000, Output: 2000, CacheRead: 500000, Total: 12000, Conversations: 3},
		Notify:            true,
	})
	if st2.Status != "Concluído" || !notify2 || st2.TasksToday != 1 {
		t.Fatalf("stop got status=%q notify=%v tasksToday=%d", st2.Status, notify2, st2.TasksToday)
	}
	if !strings.Contains(msg2, "ha-p2p-tunnel-dev") || !strings.Contains(msg2, "3.5k") {
		t.Fatalf("unexpected notification body: %s", msg2)
	}

	// Same conversation + same step must be deduplicated
	st3, notify3, _ := applyAntigravityEvent(AntigravityEvent{
		Event:             "stop",
		ConversationID:    "conv-1",
		Project:           "ha-p2p-tunnel-dev",
		Model:             "Gemini 4 Neon (High)",
		TerminationReason: "NO_TOOL_CALL",
		FullyIdle:         true,
		StepCount:         12,
		Notify:            true,
	})
	if notify3 || st3.TasksToday != 1 {
		t.Fatalf("duplicate stop was not deduplicated: notify=%v tasksToday=%d", notify3, st3.TasksToday)
	}

	ctx := buildAntigravityContext()
	if !strings.Contains(ctx, "Concluído") || !strings.Contains(ctx, "12000 novos") {
		t.Fatalf("unexpected context: %s", ctx)
	}
}
