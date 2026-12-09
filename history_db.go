package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"sync"

	_ "modernc.org/sqlite"
)

const HistoryDBPath = "/config/iabot_history.db"

var (
	historyDB   *sql.DB
	historyDBMu sync.Mutex
)

type ConversationRecord struct {
	ID              int    `json:"id"`
	DataHora        string `json:"data_hora"`
	ChatID          string `json:"chat_id"`
	Usuario         string `json:"usuario"`
	Origem          string `json:"origem"`
	MensagemUsuario string `json:"mensagem_usuario"`
	RespostaIA      string `json:"resposta_ia"`
	Modelo          string `json:"modelo"`
	Tokens          int64  `json:"tokens"`
}

func initHistoryDB() {
	historyDBMu.Lock()
	defer historyDBMu.Unlock()

	db, err := sql.Open("sqlite", HistoryDBPath)
	if err != nil {
		addLog("WARN", fmt.Sprintf("Erro ao abrir iabot_history.db: %v", err))
		return
	}

	query := `
	CREATE TABLE IF NOT EXISTS conversas (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		data_hora TEXT NOT NULL,
		chat_id TEXT NOT NULL,
		usuario TEXT NOT NULL,
		origem TEXT NOT NULL,
		mensagem_usuario TEXT NOT NULL,
		resposta_ia TEXT NOT NULL,
		modelo TEXT,
		tokens INTEGER DEFAULT 0
	);`

	if _, err := db.Exec(query); err != nil {
		addLog("WARN", fmt.Sprintf("Erro ao criar tabela conversas: %v", err))
		return
	}

	historyDB = db
	addLog("INFO", "Histórico persistente de conversas conectado em /config/iabot_history.db")
}

func saveConversationRecord(chatID, usuario, origem, msgUsuario, respIA, modelo string, tokens int64) {
	if historyDB == nil {
		return
	}
	if msgUsuario == "" && respIA == "" {
		return
	}

	historyDBMu.Lock()
	defer historyDBMu.Unlock()

	_, err := historyDB.Exec(
		`INSERT INTO conversas (data_hora, chat_id, usuario, origem, mensagem_usuario, resposta_ia, modelo, tokens) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		nowLocalString(), chatID, usuario, origem, msgUsuario, respIA, modelo, tokens,
	)
	if err != nil {
		addLog("WARN", fmt.Sprintf("Erro ao salvar conversa no SQLite: %v", err))
		return
	}

	// Mantém apenas as últimas 1000 interações para o arquivo permanecer enxuto
	_, _ = historyDB.Exec(`DELETE FROM conversas WHERE id NOT IN (SELECT id FROM conversas ORDER BY id DESC LIMIT 1000)`)
}

func listConversations(limit int) ([]ConversationRecord, error) {
	if historyDB == nil {
		return []ConversationRecord{}, nil
	}
	if limit <= 0 || limit > 500 {
		limit = 80
	}

	historyDBMu.Lock()
	defer historyDBMu.Unlock()

	rows, err := historyDB.Query(`
		SELECT id, data_hora, chat_id, usuario, origem, mensagem_usuario, resposta_ia, COALESCE(modelo, ''), COALESCE(tokens, 0)
		FROM conversas
		ORDER BY id DESC
		LIMIT ?
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []ConversationRecord
	for rows.Next() {
		var rec ConversationRecord
		if scanErr := rows.Scan(&rec.ID, &rec.DataHora, &rec.ChatID, &rec.Usuario, &rec.Origem, &rec.MensagemUsuario, &rec.RespostaIA, &rec.Modelo, &rec.Tokens); scanErr == nil {
			list = append(list, rec)
		}
	}
	if list == nil {
		list = []ConversationRecord{}
	}
	return list, nil
}

func handleConversationsAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	if r.Method == http.MethodGet {
		limit := 80
		if q := r.URL.Query().Get("limit"); q != "" {
			if parsed, err := strconv.Atoi(q); err == nil && parsed > 0 {
				limit = parsed
			}
		}
		list, err := listConversations(limit)
		if err != nil {
			http.Error(w, fmt.Sprintf(`{"error":"%v"}`, err), http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"conversations": list,
			"count":         len(list),
		})
		return
	}

	if r.Method == http.MethodDelete {
		if historyDB != nil {
			historyDBMu.Lock()
			_, err := historyDB.Exec(`DELETE FROM conversas`)
			historyDBMu.Unlock()
			if err != nil {
				http.Error(w, fmt.Sprintf(`{"error":"%v"}`, err), http.StatusInternalServerError)
				return
			}
		}
		addLog("INFO", "Histórico de conversas limpo via painel")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"success": true})
		return
	}

	http.Error(w, `{"error":"Method not allowed"}`, http.StatusMethodNotAllowed)
}
