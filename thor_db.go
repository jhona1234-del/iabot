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
	thorDB       *sql.DB
	thorDBMu     sync.Mutex
	reThorTag    = regexp.MustCompile(`\[\[THOR_LOG:(comida|agua):([0-9]+(?:[.,][0-9]+)?):([a-zA-Z]+):([^\]]*)\]\]`)
	reThorDelTag = regexp.MustCompile(`\[\[THOR_DEL:([0-9]+)\]\]`)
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

func deleteThorRecord(id int) error {
	if thorDB == nil {
		return fmt.Errorf("banco thor.db não inicializado")
	}

	thorDBMu.Lock()
	res, err := thorDB.Exec(`DELETE FROM registros_thor WHERE id = ?`, id)
	thorDBMu.Unlock()

	if err != nil {
		return err
	}

	affected, _ := res.RowsAffected()
	if affected == 0 {
		return fmt.Errorf("registro #%d não encontrado", id)
	}

	addLog("HA", fmt.Sprintf("Thor registro #%d removido do banco SQLite", id))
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

// Lista todos os registros individuais de hoje com ID e horário (HH:MM)
func getThorTodayDetails() string {
	if thorDB == nil {
		return ""
	}
	hoje := nowLocalString()[:10]

	thorDBMu.Lock()
	rows, err := thorDB.Query(`
		SELECT id, substr(data_hora, 12, 5) AS hora, tipo, quantidade, unidade, COALESCE(observacao, '')
		FROM registros_thor
		WHERE substr(data_hora, 1, 10) = ?
		ORDER BY id ASC
	`, hoje)
	if err != nil {
		thorDBMu.Unlock()
		return ""
	}
	defer rows.Close()

	var sb strings.Builder
	for rows.Next() {
		var id int
		var hora, tipo, unidade, obs string
		var qtd float64
		if err := rows.Scan(&id, &hora, &tipo, &qtd, &unidade, &obs); err == nil {
			tipoLabel := "comida"
			if tipo == "agua" {
				tipoLabel = "água"
			}
			if obs != "" {
				sb.WriteString(fmt.Sprintf("• [#%d] %s — %.0f%s de %s (%s)\n", id, hora, qtd, unidade, tipoLabel, obs))
			} else {
				sb.WriteString(fmt.Sprintf("• [#%d] %s — %.0f%s de %s\n", id, hora, qtd, unidade, tipoLabel))
			}
		}
	}
	thorDBMu.Unlock()
	return sb.String()
}

type thorDiaResumo struct {
	dia    string
	comida float64
	agua   float64
}

func queryThorLast7Days() ([]thorDiaResumo, float64, float64) {
	if thorDB == nil {
		return nil, 0, 0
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
		return nil, 0, 0
	}
	defer rows.Close()

	porDia := make(map[string]*thorDiaResumo)
	var diasOrdenados []string
	var totalComida, totalAgua float64

	for rows.Next() {
		var dia, tipo string
		var soma float64
		if err := rows.Scan(&dia, &tipo, &soma); err == nil {
			if _, ok := porDia[dia]; !ok {
				porDia[dia] = &thorDiaResumo{dia: dia}
				diasOrdenados = append(diasOrdenados, dia)
			}
			if tipo == "comida" {
				porDia[dia].comida += soma
				totalComida += soma
			} else if tipo == "agua" {
				porDia[dia].agua += soma
				totalAgua += soma
			}
		}
	}
	thorDBMu.Unlock()

	var lista []thorDiaResumo
	for _, d := range diasOrdenados {
		lista = append(lista, *porDia[d])
	}
	return lista, totalComida, totalAgua
}

func getThorWeeklySummary() string {
	dias, totalComida, totalAgua := queryThorLast7Days()
	qtdDias := len(dias)
	if qtdDias == 0 {
		return "- Histórico últimos 7 dias no banco SQLite: Nenhum registro encontrado ainda.\n"
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("- DADOS REAIS DO BANCO SQLITE (ÚLTIMOS 7 DIAS - %d dia(s) com registros):\n", qtdDias))
	sb.WriteString(fmt.Sprintf("  * Soma total dos %d dias: %.0fg de comida | %.0fml de água\n", qtdDias, totalComida, totalAgua))
	sb.WriteString(fmt.Sprintf("  * Média diária calculada (%d dias): %.1fg/dia de comida | %.1fml/dia de água\n", qtdDias, totalComida/float64(qtdDias), totalAgua/float64(qtdDias)))
	sb.WriteString("  * Valores individuais por dia (use EXATAMENTE estes valores quando o usuário pedir dia a dia ou média):\n")
	for _, r := range dias {
		sb.WriteString(fmt.Sprintf("    - Dia %s: %.0fg de comida | %.0fml de água\n", r.dia, r.comida, r.agua))
	}
	return sb.String()
}

// Relatório direto em HTML para o comando /thor (sem depender da IA)
func formatThorDirectReport() string {
	comidaHoje, aguaHoje, _ := getThorTodayTotals()
	detalhesHoje := getThorTodayDetails()
	dias, totalComida, totalAgua := queryThorLast7Days()

	var sb strings.Builder
	sb.WriteString("🐶 <b>Relatório do Thor (Banco SQLite)</b>\n\n")
	sb.WriteString(fmt.Sprintf("📅 <b>Hoje (%s):</b>\n", nowLocalString()[:10]))
	if detalhesHoje != "" {
		sb.WriteString(detalhesHoje)
	} else {
		sb.WriteString("• Nenhum registro hoje ainda.\n")
	}
	sb.WriteString(fmt.Sprintf("➡️ <b>Total de hoje:</b> %.0fg comida | %.0fml água\n", comidaHoje, aguaHoje))

	qtdDias := len(dias)
	if qtdDias > 0 {
		sb.WriteString(fmt.Sprintf("\n📊 <b>Últimos 7 dias (%d dia(s) registrados):</b>\n", qtdDias))
		for _, r := range dias {
			sb.WriteString(fmt.Sprintf("• <code>%s</code>: %.0fg comida | %.0fml água\n", r.dia, r.comida, r.agua))
		}
		sb.WriteString(fmt.Sprintf("\n📈 <b>Média diária:</b> %.1fg comida/dia | %.1fml água/dia\n", totalComida/float64(qtdDias), totalAgua/float64(qtdDias)))
	}
	sb.WriteString("\n💡 <i>Para apagar um lançamento errado, envie:</i> <code>/thor apagar ID</code>")
	return sb.String()
}

// Trata comandos diretos /thor e /thor apagar <id> sem gastar tokens do Gemini
func handleThorCommand(text string) string {
	parts := strings.Fields(strings.TrimSpace(text))
	if len(parts) >= 3 && (strings.EqualFold(parts[1], "apagar") || strings.EqualFold(parts[1], "del") || strings.EqualFold(parts[1], "remover") || strings.EqualFold(parts[1], "excluir")) {
		idStr := strings.TrimPrefix(parts[2], "#")
		id, err := strconv.Atoi(idStr)
		if err != nil || id <= 0 {
			return "⚠️ Informe um ID numérico válido. Exemplo: <code>/thor apagar 8</code>"
		}
		if err := deleteThorRecord(id); err != nil {
			return fmt.Sprintf("⚠️ Não foi possível remover: %v", err)
		}
		return fmt.Sprintf("🗑️ <b>Registro #%d apagado com sucesso!</b>\n\n%s", id, formatThorDirectReport())
	}
	return formatThorDirectReport()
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
	comida, agua, _ := getThorTodayTotals()
	detalhesHoje := getThorTodayDetails()
	resumoSemanal := getThorWeeklySummary()

	var sb strings.Builder
	sb.WriteString("\n\nCONTROLE DE ALIMENTAÇÃO DO CACHORRO THOR (FONTE OFICIAL SQLITE):\n")
	sb.WriteString(fmt.Sprintf("- Hoje (%s) total acumulado até este segundo: %.0fg de comida | %.0fml de água\n", nowLocalString()[:10], comida, agua))
	if detalhesHoje != "" {
		sb.WriteString("- Registros individuais de hoje com [#ID] e horários:\n")
		sb.WriteString(detalhesHoje)
	}
	sb.WriteString(resumoSemanal)
	sb.WriteString("- REGRA 1 (NOVO REGISTRO): Sempre que o usuário informar que deu comida, patê, ração ou água para o Thor, confirme APENAS o que acabou de ser dado (NÃO calcule nem cite o novo total acumulado na sua frase, pois o sistema anexará o extrato exato do banco automaticamente) E inclua no final exato da sua mensagem a tag oculta: [[THOR_LOG:tipo:quantidade:unidade:observacao]] onde tipo é 'comida' ou 'agua', quantidade é apenas número, unidade é 'g' ou 'ml'. Exemplo: [[THOR_LOG:comida:20:g:patê]]\n")
	sb.WriteString("- REGRA 2 (APAGAR / CORRIGIR REGISTRO ERRADO): Se o usuário pedir para apagar, remover ou cancelar um lançamento errado, identifique o número ID correspondente na lista '[#ID]' acima, confirme qual registro será excluído (NÃO invente o novo total) E inclua no final exato da resposta a tag oculta: [[THOR_DEL:ID]] (exemplo: [[THOR_DEL:8]]). Nunca diga que apagou sem emitir [[THOR_DEL:ID]].\n")
	sb.WriteString("- REGRA 3 (CONSULTA DO DIA OU SEMANA): Se o usuário apenas perguntar como foi o dia de hoje ou a semana (sem registrar nem apagar nada), liste os horários individuais de hoje da lista acima e o total acumulado exato.\n")
	return sb.String()
}

func processThorGeminiReply(reply, userName string) string {
	changedCount := 0

	// 1. Executa exclusões reais no banco
	delMatches := reThorDelTag.FindAllStringSubmatch(reply, -1)
	for _, m := range delMatches {
		if len(m) == 2 {
			if id, err := strconv.Atoi(m[1]); err == nil && id > 0 {
				if delErr := deleteThorRecord(id); delErr == nil {
					changedCount++
				}
			}
		}
	}

	// 2. Executa novas inclusões reais no banco
	logMatches := reThorTag.FindAllStringSubmatch(reply, -1)
	for _, m := range logMatches {
		if len(m) == 5 {
			tipo := m[1]
			qtdStr := strings.ReplaceAll(m[2], ",", ".")
			qtd, err := strconv.ParseFloat(qtdStr, 64)
			unidade := m[3]
			obs := m[4]
			if err == nil && qtd > 0 {
				if saveErr := saveThorRecord(tipo, qtd, unidade, obs, userName); saveErr == nil {
					changedCount++
				}
			}
		}
	}

	cleaned := reThorTag.ReplaceAllString(reply, "")
	cleaned = reThorDelTag.ReplaceAllString(cleaned, "")
	cleaned = strings.TrimSpace(cleaned)

	// Se inseriu ou apagou algo no SQLite, anexa o extrato real recalculado do banco
	if changedCount > 0 {
		comidaHoje, aguaHoje, _ := getThorTodayTotals()
		detalhesHoje := getThorTodayDetails()
		var sb strings.Builder
		if cleaned != "" {
			sb.WriteString(cleaned)
			sb.WriteString("\n\n")
		}
		sb.WriteString("📋 **Resumo atualizado de hoje:**\n")
		if detalhesHoje != "" {
			sb.WriteString(detalhesHoje)
		} else {
			sb.WriteString("• Nenhum registro hoje.\n")
		}
		sb.WriteString(fmt.Sprintf("**Total real de hoje:** %.0fg de comida | %.0fml de água", comidaHoje, aguaHoje))
		return sb.String()
	}

	return cleaned
}
