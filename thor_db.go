package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

const ThorDBPath = "/config/thor.db"

var (
	thorDB   *sql.DB
	thorDBMu sync.Mutex
	reThorTag = regexp.MustCompile(`\[\[THOR_LOG:(comida|agua):([0-9]+(?:[.,][0-9]+)?):([a-zA-Z]+):([^\]]*)\]\]`)
)

// Inicializa o banco SQLite em /config/thor.db
func initThorDB() {
	thorDBMu.Lock()
	defer thorDBMu.Unlock()

	db, err := sql.Open("sqlite", ThorDBPath)
	if err != nil {
		addLog("WARN", fmt.Sprintf("Erro ao abrir thor.db: %v", err))
		return
	}

	query := `
	CREATE TABLE IF NOT EXISTS registros_thor (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		data_hora TEXT NOT NULL,
		tipo TEXT NOT NULL,
		quantidade REAL NOT NULL,
		unidade TEXT NOT NULL,
		observacao TEXT,
		registrado_por TEXT
	);`

	if _, err := db.Exec(query); err != nil {
		addLog("WARN", fmt.Sprintf("Erro ao criar tabela registros_thor: %v", err))
		return
	}

	thorDB = db
	addLog("INFO", "Banco de dados do Thor conectado em /config/thor.db")
	go updateThorSensors()
}

func nowLocalString() string {
	now := time.Now()
	if now.Location().String() == "UTC" {
		now = now.In(time.FixedZone("BRT", -3*3600))
	}
	return now.Format("2006-01-02 15:04:05")
}

// Grava o registro no SQLite e atualiza os sensores do HA
func saveThorRecord(tipo string, qtd float64, unidade, obs, usuario string) error {
	if thorDB == nil {
		return fmt.Errorf("banco thor.db não inicializado")
	}

	thorDBMu.Lock()
	_, err := thorDB.Exec(
		`INSERT INTO registros_thor (data_hora, tipo, quantidade, unidade, observacao, registrado_por) VALUES (?, ?, ?, ?, ?, ?)`,
		nowLocalString(), tipo, qtd, unidade, strings.TrimSpace(obs), usuario,
	)
	thorDBMu.Unlock()

	if err != nil {
		return err
	}

	addLog("HA", fmt.Sprintf("Thor registrado: %.0f%s de %s (%s)", qtd, unidade, tipo, usuario))
	go updateThorSensors()
	return nil
}

// Calcula os totais do dia atual
func getThorTodayTotals() (comidaTotal float64, aguaTotal float64, ultimoRegistro string) {
	if thorDB == nil {
		return 0, 0, ""
	}
	hoje := nowLocalString()[:10] // YYYY-MM-DD

	thorDBMu.Lock()
	defer thorDBMu.Unlock()

	_ = thorDB.QueryRow(`SELECT COALESCE(SUM(quantidade), 0) FROM registros_thor WHERE tipo = 'comida' AND data_hora LIKE ?`, hoje+"%").Scan(&comidaTotal)
	_ = thorDB.QueryRow(`SELECT COALESCE(SUM(quantidade), 0) FROM registros_thor WHERE tipo = 'agua' AND data_hora LIKE ?`, hoje+"%").Scan(&aguaTotal)
	_ = thorDB.QueryRow(`SELECT COALESCE(data_hora || ' (' || quantidade || unidade || ' ' || tipo || ')', '') FROM registros_thor ORDER BY id DESC LIMIT 1`).Scan(&ultimoRegistro)

	return comidaTotal, aguaTotal, ultimoRegistro
}

// Envia os totais para sensor.thor_comida_hoje e sensor.thor_agua_hoje no Home Assistant
func updateThorSensors() {
	token := os.Getenv("SUPERVISOR_TOKEN")
	if token == "" || thorDB == nil {
		return
	}

	comida, agua, ultimo := getThorTodayTotals()

	postState := func(entityID string, value float64, unit, friendly, icon string) {
		body := map[string]interface{}{
			"state": fmt.Sprintf("%.0f", value),
			"attributes": map[string]interface{}{
				"friendly_name":       friendly,
				"unit_of_measurement": unit,
				"icon":                icon,
				"ultimo_registro":     ultimo,
			},
		}
		payload, _ := json.Marshal(body)
		req, err := http.NewRequest("POST", "http://supervisor/core/api/states/"+entityID, bytes.NewBuffer(payload))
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

	postState("sensor.thor_comida_hoje", comida, "g", "Thor Comida Hoje", "mdi:food-drumstick")
	postState("sensor.thor_agua_hoje", agua, "ml", "Thor Água Hoje", "mdi:water")
}

// Injeta os dados do Thor no prompt do Gemini (permite perguntar históricos pelo Telegram)
func buildThorContext() string {
	if thorDB == nil {
		return ""
	}
	comida, agua, ultimo := getThorTodayTotals()

	var sb strings.Builder
	sb.WriteString("\n\nCONTROLE DE ALIMENTAÇÃO DO CACHORRO THOR:\n")
	sb.WriteString(fmt.Sprintf("- Hoje o Thor já comeu: %.0fg | Bebeu: %.0fml\n", comida, agua))
	if ultimo != "" {
		sb.WriteString(fmt.Sprintf("- Último registro: %s\n", ultimo))
	}
	sb.WriteString("- REGRA DE REGISTRO: Sempre que o usuário informar que deu comida, patê, ração ou água para o Thor, confirme amigavelmente na resposta E inclua no final exato da sua mensagem a tag oculta: [[THOR_LOG:tipo:quantidade:unidade:observacao]] onde tipo é 'comida' ou 'agua', quantidade é apenas número, unidade é 'g' ou 'ml'. Exemplo: [[THOR_LOG:comida:20:g:patê]]\n")
	return sb.String()
}

// Intercepta a tag [[THOR_LOG:...]] devolvida pelo Gemini, salva no .db e limpa o texto
func processThorGeminiReply(reply, userName string) string {
	matches := reThorTag.FindAllStringSubmatch(reply, -1)
	for _, m := range matches {
		if len(m) == 5 {
			tipo := m[1]
			qtdStr := strings.ReplaceAll(m[2], ",", ".")
			qtd, err := strconv.ParseFloat(qtdStr, 64)
			unidade := m[3]
			obs := m[4]
			if err == nil && qtd > 0 {
				_ = saveThorRecord(tipo, qtd, unidade, obs, userName)
			}
		}
	}
	cleaned := reThorTag.ReplaceAllString(reply, "")
	return strings.TrimSpace(cleaned)
}
