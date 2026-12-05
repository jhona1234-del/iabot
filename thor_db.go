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
	thorDB    *sql.DB
	thorDBMu  sync.Mutex
	reThorTag = regexp.MustCompile(`\[\[THOR_LOG:(comida|agua):([0-9]+(?:[.,][0-9]+)?):([a-zA-Z]+):([^\]]*)\]\]`)
)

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

func nowLocalTime() time.Time {
	now := time.Now()
	if now.Location().String() == "UTC" {
		now = now.In(time.FixedZone("BRT", -3*3600))
	}
	return now
}

func nowLocalString() string {
	return nowLocalTime().Format("2006-01-02 15:04:05")
}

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

func getThorTodayTotals() (comidaTotal float64, aguaTotal float64, ultimoRegistro string) {
	if thorDB == nil {
		return 0, 0, ""
	}
	hoje := nowLocalString()[:10]

	thorDBMu.Lock()
	defer thorDBMu.Unlock()

	_ = thorDB.QueryRow(`SELECT COALESCE(SUM(quantidade), 0) FROM registros_thor WHERE tipo = 'comida' AND data_hora LIKE ?`, hoje+"%").Scan(&comidaTotal)
	_ = thorDB.QueryRow(`SELECT COALESCE(SUM(quantidade), 0) FROM registros_thor WHERE tipo = 'agua' AND data_hora LIKE ?`, hoje+"%").Scan(&aguaTotal)
	_ = thorDB.QueryRow(`SELECT COALESCE(data_hora || ' (' || quantidade || unidade || ' ' || tipo || ')', '') FROM registros_thor ORDER BY id DESC LIMIT 1`).Scan(&ultimoRegistro)

	return comidaTotal, aguaTotal, ultimoRegistro
}

// Consulta o histórico dos últimos 7 dias agrupado por dia no SQLite
func getThorWeeklySummary() string {
	if thorDB == nil {
		return ""
	}

	dataCorte := nowLocalTime().AddDate(0, 0, -6).Format("2006-01-02")

	thorDBMu.Lock()
	rows, err := thorDB.Query(`
		SELECT substr(data_hora, 1, 10) AS dia, tipo, COALESCE(SUM(quantidade), 0)
		FROM registros_thor
		WHERE substr(data_hora, 1, 10) >= ?
		GROUP BY dia, tipo
		ORDER BY dia ASC
	`, dataCorte)
	if err != nil {
		thorDBMu.Unlock()
		return ""
	}
	defer rows.Close()

	type diaResumo struct {
		comida float64
		agua   float64
	}
	porDia := make(map[string]*diaResumo)
	var diasOrdenados []string
	var totalComida7d, totalAgua7d float64

	for rows.Next() {
		var dia, tipo string
		var soma float64
		if err := rows.Scan(&dia, &tipo, &soma); err == nil {
			if _, ok := porDia[dia]; !ok {
				porDia[dia] = &diaResumo{}
				diasOrdenados = append(diasOrdenados, dia)
			}
			if tipo == "comida" {
				porDia[dia].comida += soma
				totalComida7d += soma
			} else if tipo == "agua" {
				porDia[dia].agua += soma
				totalAgua7d += soma
			}
		}
	}
	thorDBMu.Unlock()

	qtdDias := len(diasOrdenados)
	if qtdDias == 0 {
		return "- Histórico últimos 7 dias: Nenhum registro encontrado ainda.\n"
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("- Resumo últimos 7 dias (%d dia(s) com registro):\n", qtdDias))
	sb.WriteString(fmt.Sprintf("  * Total acumulado: %.0fg de comida | %.0fml de água\n", totalComida7d, totalAgua7d))
	sb.WriteString(fmt.Sprintf("  * Média por dia registrado (%d dias): %.1fg/dia de comida | %.1fml/dia de água\n", qtdDias, totalComida7d/float64(qtdDias), totalAgua7d/float64(qtdDias)))
	sb.WriteString("  * Detalhamento diário:\n")
	for _, d := range diasOrdenados {
		r := porDia[d]
		sb.WriteString(fmt.Sprintf("    - %s: %.0fg comida, %.0fml água\n", d, r.comida, r.agua))
	}
	return sb.String()
}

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

func buildThorContext() string {
	if thorDB == nil {
		return ""
	}
	comida, agua, ultimo := getThorTodayTotals()
	resumoSemanal := getThorWeeklySummary()

	var sb strings.Builder
	sb.WriteString("\n\nCONTROLE DE ALIMENTAÇÃO DO CACHORRO THOR:\n")
	sb.WriteString(fmt.Sprintf("- Hoje (%s) o Thor já comeu: %.0fg | Bebeu: %.0fml\n", nowLocalString()[:10], comida, agua))
	if ultimo != "" {
		sb.WriteString(fmt.Sprintf("- Último registro: %s\n", ultimo))
	}
	sb.WriteString(resumoSemanal)
	sb.WriteString("- REGRA DE REGISTRO: Sempre que o usuário informar que deu comida, patê, ração ou água para o Thor, confirme amigavelmente na resposta E inclua no final exato da sua mensagem a tag oculta: [[THOR_LOG:tipo:quantidade:unidade:observacao]] onde tipo é 'comida' ou 'agua', quantidade é apenas número, unidade é 'g' ou 'ml'. Exemplo: [[THOR_LOG:comida:20:g:patê]]\n")
	return sb.String()
}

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
