package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestHandleAskValidation(t *testing.T) {
	// 1. Metodo GET -> 405
	reqGet := httptest.NewRequest(http.MethodGet, "/api/ask", nil)
	recGet := httptest.NewRecorder()
	handleAsk(recGet, reqGet)
	if recGet.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", recGet.Code)
	}
	var respGet map[string]interface{}
	if err := json.Unmarshal(recGet.Body.Bytes(), &respGet); err != nil {
		t.Fatalf("invalid JSON on 405: %v", err)
	}
	if respGet["success"] != false {
		t.Fatalf("expected success=false on 405")
	}

	// 2. JSON invalido -> 400
	reqBad := httptest.NewRequest(http.MethodPost, "/api/ask", bytes.NewBufferString("{bad"))
	recBad := httptest.NewRecorder()
	handleAsk(recBad, reqBad)
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid JSON, got %d", recBad.Code)
	}

	// 3. Pergunta vazia -> 400
	reqEmpty := httptest.NewRequest(http.MethodPost, "/api/ask", bytes.NewBufferString(`{"question":"   ","user":"Jhonatan"}`))
	recEmpty := httptest.NewRecorder()
	handleAsk(recEmpty, reqEmpty)
	if recEmpty.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty question, got %d", recEmpty.Code)
	}

	// 4. action=export_logs com content vazio -> 400
	reqExportEmpty := httptest.NewRequest(http.MethodPost, "/api/ask", bytes.NewBufferString(`{"action":"export_logs","format":"log","content":""}`))
	recExportEmpty := httptest.NewRecorder()
	handleAsk(recExportEmpty, reqExportEmpty)
	if recExportEmpty.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty export_logs content, got %d", recExportEmpty.Code)
	}
}

func TestHandleBandLogsValidation(t *testing.T) {
	reqGet := httptest.NewRequest(http.MethodGet, "/api/band/logs", nil)
	recGet := httptest.NewRecorder()
	handleBandLogs(recGet, reqGet)
	if recGet.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", recGet.Code)
	}

	reqBad := httptest.NewRequest(http.MethodPost, "/api/band/logs", bytes.NewBufferString("{bad"))
	recBad := httptest.NewRecorder()
	handleBandLogs(recBad, reqBad)
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid JSON, got %d", recBad.Code)
	}

	reqEmpty := httptest.NewRequest(http.MethodPost, "/api/band/logs", bytes.NewBufferString(`{"format":"json","content":"   "}`))
	recEmpty := httptest.NewRecorder()
	handleBandLogs(recEmpty, reqEmpty)
	if recEmpty.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty content, got %d", recEmpty.Code)
	}
}

func TestDecodeBandPayload(t *testing.T) {
	original := "rest_command.herbie_telegram\n\"aspas\" +25g pão café"
	encoded := "URI:" + url.PathEscape(original)
	got := decodeBandPayload(encoded)
	if got != original {
		t.Fatalf("got %q, want %q", got, original)
	}
	if decodeBandPayload("/thor") != "/thor" {
		t.Fatalf("expected plain text unchanged")
	}
}

func TestHandleSendTelegramBandTunnel(t *testing.T) {
	// /thor via Zero-YAML tunnel
	bodyAsk := `{"target":"__band_ask__:tg=0:Jhonatan","message":"/thor"}`
	reqAsk := httptest.NewRequest(http.MethodPost, "/api/send_telegram", bytes.NewBufferString(bodyAsk))
	recAsk := httptest.NewRecorder()
	handleSendTelegram(recAsk, reqAsk)
	if recAsk.Code != http.StatusOK {
		t.Fatalf("expected 200 for __band_ask__ /thor, got %d: %s", recAsk.Code, recAsk.Body.String())
	}
	var respAsk map[string]interface{}
	if err := json.Unmarshal(recAsk.Body.Bytes(), &respAsk); err != nil {
		t.Fatalf("invalid JSON response: %v", err)
	}
	if respAsk["band_tunnel"] != true {
		t.Fatalf("expected band_tunnel=true, got %v", respAsk["band_tunnel"])
	}
	if respAsk["success"] != true {
		t.Fatalf("expected success=true, got %v", respAsk["success"])
	}
	ans, _ := respAsk["answer"].(string)
	if ans == "" {
		t.Fatalf("expected non-empty answer for /thor")
	}

	// __band_export__ com content vazio (URI de espacos) -> 400
	bodyExp := `{"target":"__band_export__:json:Jhonatan","message":"URI:%20%20%20"}`
	reqExp := httptest.NewRequest(http.MethodPost, "/api/send_telegram", bytes.NewBufferString(bodyExp))
	recExp := httptest.NewRecorder()
	handleSendTelegram(recExp, reqExp)
	if recExp.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty __band_export__, got %d: %s", recExp.Code, recExp.Body.String())
	}
}

func TestCleanBandAnswer(t *testing.T) {
	raw := "<b>Tudo</b> **certo** com __a casa__ e `luzes`. [[TRANSCRICAO: resumo oculto]]"
	got := cleanBandAnswer(raw)
	want := "Tudo certo com a casa e luzes."
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
