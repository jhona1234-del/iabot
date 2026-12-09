package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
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
	thorDB          *sql.DB
	thorDBMu        sync.Mutex
	reThorTag       = regexp.MustCompile(`\[\[THOR_LOG:(comida|agua):([0-9]+(?:[.,][0-9]+)?):([a-zA-Z]+):([^\]]*)\]\]`)
	reThorDelTag    = regexp.MustCompile(`\[\[THOR_DEL:([0-9]+)\]\]`)
	reQuickThorPair = regexp.MustCompile(`([0-9]+(?:[.,][0-9]+)?)\s*(g|gr|grama|gramas|ml|mls)\b`)
)

func getPetSettings() (petName string, foodGoal float64, waterGoal float64) {
	settingsMu.RLock()
	petName = strings.TrimSpace(settings.PetName)
	foodGoal = settings.PetFoodGoal
	waterGoal = settings.PetWaterGoal
	settingsMu.RUnlock()

	if petName == "" {
		petName = "Thor"
	}
	if foodGoal <= 0 {
		foodGoal = 140
	}
	if waterGoal <= 0 {
		waterGoal = 80
	}
	return petName, foodGoal, waterGoal
}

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
		registrado_por TEXT,
		pet TEXT DEFAULT 'Thor'
	);`

	if _, err := db.Exec(query); err != nil {
		addLog("WARN", fmt.Sprintf("Erro ao criar tabela registros_thor: %v", err))
		return
	}

	// Migração segura para bancos pré-existentes sem a coluna pet
	_, _ = db.Exec(`ALTER TABLE registros_thor ADD COLUMN pet TEXT DEFAULT 'Thor'`)

	thorDB = db
	petName, _, _ := getPetSettings()
	addLog("INFO", fmt.Sprintf("Banco de dados do %s conectado em /config/thor.db", petName))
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
	petName, _, _ := getPetSettings()

	thorDBMu.Lock()
	_, err := thorDB.Exec(
		`INSERT INTO registros_thor (data_hora, tipo, quantidade, unidade, observacao, registrado_por, pet) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		nowLocalString(), tipo, qtd, unidade, "", usuario, petName,
	)
	thorDBMu.Unlock()

	if err != nil {
		return err
	}

	addLog("HA", fmt.Sprintf("%s registrado: %.0f%s de %s (%s)", petName, qtd, unidade, tipo, usuario))
	updateThorSensors()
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

	petName, _, _ := getPetSettings()
	addLog("HA", fmt.Sprintf("%s registro #%d removido do banco SQLite", petName, id))
	updateThorSensors()
	return nil
}

func deleteLastTodayThorRecord() (int, string, float64, string, error) {
	if thorDB == nil {
		return 0, "", 0, "", fmt.Errorf("banco thor.db não inicializado")
	}
	hoje := nowLocalString()[:10]

	thorDBMu.Lock()
	var id int
	var tipo, unidade string
	var qtd float64
	err := thorDB.QueryRow(`
		SELECT id, tipo, quantidade, unidade
		FROM registros_thor
		WHERE substr(data_hora, 1, 10) = ?
		ORDER BY id DESC
		LIMIT 1
	`, hoje).Scan(&id, &tipo, &qtd, &unidade)
	if err != nil {
		thorDBMu.Unlock()
		return 0, "", 0, "", fmt.Errorf("nenhum registro de hoje encontrado para desfazer")
	}
	_, delErr := thorDB.Exec(`DELETE FROM registros_thor WHERE id = ?`, id)
	thorDBMu.Unlock()

	if delErr != nil {
		return 0, "", 0, "", delErr
	}

	petName, _, _ := getPetSettings()
	addLog("HA", fmt.Sprintf("%s último registro de hoje (#%d: %.0f%s %s) desfeito", petName, id, qtd, unidade, tipo))
	updateThorSensors()
	return id, tipo, qtd, unidade, nil
}

func getThorDateTotals(dateStr string) (comidaTotal float64, aguaTotal float64) {
	if thorDB == nil {
		return 0, 0
	}

	thorDBMu.Lock()
	defer thorDBMu.Unlock()

	_ = thorDB.QueryRow(`SELECT COALESCE(SUM(quantidade), 0) FROM registros_thor WHERE tipo = 'comida' AND substr(data_hora, 1, 10) = ?`, dateStr).Scan(&comidaTotal)
	_ = thorDB.QueryRow(`SELECT COALESCE(SUM(quantidade), 0) FROM registros_thor WHERE tipo = 'agua' AND substr(data_hora, 1, 10) = ?`, dateStr).Scan(&aguaTotal)

	return comidaTotal, aguaTotal
}

func getThorTodayTotals() (comidaTotal float64, aguaTotal float64, ultimoRegistro string) {
	if thorDB == nil {
		return 0, 0, ""
	}
	hoje := nowLocalString()[:10]
	comidaTotal, aguaTotal = getThorDateTotals(hoje)

	thorDBMu.Lock()
	defer thorDBMu.Unlock()

	_ = thorDB.QueryRow(`SELECT COALESCE(data_hora || ' (' || quantidade || unidade || ' ' || tipo || ')', '') FROM registros_thor ORDER BY id DESC LIMIT 1`).Scan(&ultimoRegistro)

	return comidaTotal, aguaTotal, ultimoRegistro
}

type thorTipoStats struct {
	ultimoRegistro string
	ultimoHorario  string
	lancamentos    int
}

func getThorTypeStats(tipo string) thorTipoStats {
	var st thorTipoStats
	if thorDB == nil {
		return st
	}
	hoje := nowLocalString()[:10]

	thorDBMu.Lock()
	defer thorDBMu.Unlock()

	_ = thorDB.QueryRow(`SELECT COUNT(*) FROM registros_thor WHERE tipo = ? AND substr(data_hora, 1, 10) = ?`, tipo, hoje).Scan(&st.lancamentos)
	_ = thorDB.QueryRow(`SELECT COALESCE(data_hora || ' (' || printf('%.0f', quantidade) || unidade || ')', '') FROM registros_thor WHERE tipo = ? ORDER BY id DESC LIMIT 1`, tipo).Scan(&st.ultimoRegistro)
	_ = thorDB.QueryRow(`SELECT COALESCE(substr(data_hora, 12, 5), '') FROM registros_thor WHERE tipo = ? AND substr(data_hora, 1, 10) = ? ORDER BY id DESC LIMIT 1`, tipo, hoje).Scan(&st.ultimoHorario)

	return st
}

// Lista todos os registros individuais de uma data com ID e horário (HH:MM)
func getThorDateDetails(dateStr string) string {
	if thorDB == nil {
		return ""
	}

	thorDBMu.Lock()
	rows, err := thorDB.Query(`
		SELECT id, substr(data_hora, 12, 5) AS hora, tipo, quantidade, unidade
		FROM registros_thor
		WHERE substr(data_hora, 1, 10) = ?
		ORDER BY id ASC
	`, dateStr)
	if err != nil {
		thorDBMu.Unlock()
		return ""
	}
	defer rows.Close()

	var sb strings.Builder
	for rows.Next() {
		var id int
		var hora, tipo, unidade string
		var qtd float64
		if err := rows.Scan(&id, &hora, &tipo, &qtd, &unidade); err == nil {
			tipoLabel := "comida"
			if tipo == "agua" {
				tipoLabel = "água"
			}
			sb.WriteString(fmt.Sprintf("• [#%d] %s — %.0f%s de %s\n", id, hora, qtd, unidade, tipoLabel))
		}
	}
	thorDBMu.Unlock()
	return sb.String()
}

// Lista todos os registros individuais de hoje com ID e horário (HH:MM)
func getThorTodayDetails() string {
	return getThorDateDetails(nowLocalString()[:10])
}

type thorDiaResumo struct {
	Dia    string  `json:"dia"`
	Comida float64 `json:"comida"`
	Agua   float64 `json:"agua"`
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
				porDia[dia] = &thorDiaResumo{Dia: dia}
				diasOrdenados = append(diasOrdenados, dia)
			}
			if tipo == "comida" {
				porDia[dia].Comida += soma
				totalComida += soma
			} else if tipo == "agua" {
				porDia[dia].Agua += soma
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
		sb.WriteString(fmt.Sprintf("    - Dia %s: %.0fg de comida | %.0fml de água\n", r.Dia, r.Comida, r.Agua))
	}
	return sb.String()
}

func buildThorSummaryBlock() string {
	comidaHoje, aguaHoje, _ := getThorTodayTotals()
	detalhesHoje := getThorTodayDetails()
	var sb strings.Builder
	sb.WriteString("📋 **Resumo atualizado de hoje:**\n")
	if detalhesHoje != "" {
		sb.WriteString(detalhesHoje)
	} else {
		sb.WriteString("• Nenhum registro hoje.\n")
	}
	sb.WriteString(fmt.Sprintf("**Total real de hoje:** %.0fg de comida | %.0fml de água", comidaHoje, aguaHoje))
	return sb.String()
}

// Atalho instantâneo para mensagens diretas tipo "+26g", "+15g +5ml", "+18 ml"
func tryQuickThorShorthand(text, userName string) (spoken string, summary string, handled bool) {
	trimmed := strings.TrimSpace(text)
	if !strings.HasPrefix(trimmed, "+") {
		return "", "", false
	}

	// Garante que o texto contém somente quantidades g/ml e conectivos simples
	cleanedCheck := reQuickThorPair.ReplaceAllString(strings.ToLower(trimmed), "")
	cleanedCheck = strings.NewReplacer("+", "", ",", "", " ", "", "de", "", "e", "", "comida", "", "racao", "", "ração", "", "pate", "", "patê", "", "agua", "", "água", "", "pro", "", "para", "", "thor", "").Replace(cleanedCheck)
	if cleanedCheck != "" {
		return "", "", false
	}

	matches := reQuickThorPair.FindAllStringSubmatch(strings.ToLower(trimmed), -1)
	if len(matches) == 0 {
		return "", "", false
	}

	petName, _, _ := getPetSettings()
	var items []string
	savedCount := 0
	for _, m := range matches {
		qtdStr := strings.ReplaceAll(m[1], ",", ".")
		qtd, err := strconv.ParseFloat(qtdStr, 64)
		if err != nil || qtd <= 0 {
			continue
		}
		rawUnit := m[2]
		tipo := "comida"
		unidade := "g"
		label := "de comida"
		if strings.HasPrefix(rawUnit, "ml") {
			tipo = "agua"
			unidade = "ml"
			label = "de água"
		}
		if err := saveThorRecord(tipo, qtd, unidade, tipo, userName); err == nil {
			savedCount++
			items = append(items, fmt.Sprintf("%.0f%s %s", qtd, unidade, label))
		}
	}

	if savedCount == 0 {
		return "", "", false
	}

	spoken = fmt.Sprintf("Anotado na hora, %s! Registrei %s pro %s 🐾", userName, strings.Join(items, " e "), petName)
	return spoken, buildThorSummaryBlock(), true
}

// Relatório direto em HTML para o comando /thor (sem depender da IA)
func formatThorDirectReport() string {
	petName, _, _ := getPetSettings()
	now := nowLocalTime()
	hoje := now.Format("2006-01-02")
	ontem := now.AddDate(0, 0, -1).Format("2006-01-02")
	comidaHoje, aguaHoje, _ := getThorTodayTotals()
	detalhesHoje := getThorTodayDetails()
	dias, totalComida, totalAgua := queryThorLast7Days()

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("🐶 <b>Relatório do %s (Banco SQLite)</b>\n\n", petName))
	if now.Hour() < 6 && comidaHoje == 0 && aguaHoje == 0 {
		comidaOntem, aguaOntem := getThorDateTotals(ontem)
		detalhesOntem := getThorDateDetails(ontem)
		sb.WriteString(fmt.Sprintf("🌙 <b>Ontem (%s — último dia fechado):</b>\n", ontem))
		if detalhesOntem != "" {
			sb.WriteString(detalhesOntem)
		} else {
			sb.WriteString("• Nenhum registro ontem.\n")
		}
		sb.WriteString(fmt.Sprintf("➡️ <b>Total de ontem:</b> %.0fg comida | %.0fml água\n", comidaOntem, aguaOntem))
		sb.WriteString(fmt.Sprintf("\n📅 <b>Hoje (%s):</b> 0g comida | 0ml água (dia recém começou)\n", hoje))
	} else {
		sb.WriteString(fmt.Sprintf("📅 <b>Hoje (%s):</b>\n", hoje))
		if detalhesHoje != "" {
			sb.WriteString(detalhesHoje)
		} else {
			sb.WriteString("• Nenhum registro hoje ainda.\n")
		}
		sb.WriteString(fmt.Sprintf("➡️ <b>Total de hoje:</b> %.0fg comida | %.0fml água\n", comidaHoje, aguaHoje))
	}

	qtdDias := len(dias)
	if qtdDias > 0 {
		sb.WriteString(fmt.Sprintf("\n📊 <b>Últimos 7 dias (%d dia(s) registrados):</b>\n", qtdDias))
		for _, r := range dias {
			sb.WriteString(fmt.Sprintf("• <code>%s</code>: %.0fg comida | %.0fml água\n", r.Dia, r.Comida, r.Agua))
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

	petName, foodGoal, waterGoal := getPetSettings()
	comida, agua, _ := getThorTodayTotals()
	comidaStats := getThorTypeStats("comida")
	aguaStats := getThorTypeStats("agua")
	dias, totalComida7d, totalAgua7d := queryThorLast7Days()
	qtdDias := len(dias)
	mediaComida := 0.0
	mediaAgua := 0.0
	if qtdDias > 0 {
		mediaComida = math.Round((totalComida7d/float64(qtdDias))*10) / 10
		mediaAgua = math.Round((totalAgua7d/float64(qtdDias))*10) / 10
	}

	detalhes := getThorTodayDetails()
	extratoText := detalhes
	if extratoText == "" {
		extratoText = "• Nenhum registro hoje ainda."
	}
	extratoMarkdown := fmt.Sprintf("%s\n**Total de hoje:** %.0fg comida · %.0fml água\n**Média (7d):** %.1fg/dia · %.1fml/dia",
		strings.TrimSpace(extratoText), comida, agua, mediaComida, mediaAgua)

	postState := func(entityID string, value float64, unit, friendly, icon string, goal float64, stats thorTipoStats, media7d float64) {
		pct := 0.0
		if goal > 0 {
			pct = math.Round((value / goal) * 100)
		}
		body := map[string]interface{}{
			"state": fmt.Sprintf("%.0f", value),
			"attributes": map[string]interface{}{
				"friendly_name":       friendly,
				"unit_of_measurement": unit,
				"state_class":         "measurement",
				"icon":                icon,
				"pet":                 petName,
				"ultimo_registro":     stats.ultimoRegistro,
				"ultimo_horario":      stats.ultimoHorario,
				"lancamentos_hoje":    stats.lancamentos,
				"meta_diaria":         goal,
				"percentual_meta":     pct,
				"media_7d":            media7d,
				"extrato_hoje":        extratoMarkdown,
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

	postState("sensor.thor_comida_hoje", comida, "g", fmt.Sprintf("%s Comida Hoje", petName), "mdi:food-drumstick", foodGoal, comidaStats, mediaComida)
	postState("sensor.thor_agua_hoje", agua, "ml", fmt.Sprintf("%s Água Hoje", petName), "mdi:water", waterGoal, aguaStats, mediaAgua)
}

func buildThorContext() string {
	if thorDB == nil {
		return ""
	}
	petName, foodGoal, waterGoal := getPetSettings()
	now := nowLocalTime()
	hoje := now.Format("2006-01-02")
	ontem := now.AddDate(0, 0, -1).Format("2006-01-02")
	comida, agua, _ := getThorTodayTotals()
	comidaOntem, aguaOntem := getThorDateTotals(ontem)
	detalhesHoje := getThorTodayDetails()
	resumoSemanal := getThorWeeklySummary()

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("\n\nCONTROLE DE ALIMENTAÇÃO DO PET %s (FONTE OFICIAL SQLITE):\n", strings.ToUpper(petName)))
	if now.Hour() < 6 && comida == 0 && agua == 0 {
		sb.WriteString(fmt.Sprintf("- ATENÇÃO (MADRUGADA / TARDE DA NOITE): Agora são %02d:%02d e o dia de hoje (%s) recém começou e está zerado (0g/0ml). Se o usuário perguntar quanto o %s comeu ou bebeu, responda de forma RESUMIDA com o fechamento do dia anterior (ontem, %s: %.0fg de comida e %.0fml de água), mencionando apenas de passagem que hoje ainda não há registros.\n", now.Hour(), now.Minute(), hoje, petName, ontem, comidaOntem, aguaOntem))
		if detalhesOntem := getThorDateDetails(ontem); detalhesOntem != "" {
			sb.WriteString(fmt.Sprintf("- Registros individuais de ontem (%s):\n", ontem))
			sb.WriteString(detalhesOntem)
		}
	}
	sb.WriteString(fmt.Sprintf("- Hoje (%s) total acumulado até este segundo: %.0fg de comida (meta %.0fg) | %.0fml de água (meta %.0fml)\n", hoje, comida, foodGoal, agua, waterGoal))
	sb.WriteString(fmt.Sprintf("- Ontem (%s) fechamento: %.0fg de comida | %.0fml de água\n", ontem, comidaOntem, aguaOntem))
	if detalhesHoje != "" {
		sb.WriteString("- Registros individuais de hoje com [#ID] e horários:\n")
		sb.WriteString(detalhesHoje)
	}
	sb.WriteString(resumoSemanal)
	sb.WriteString(fmt.Sprintf("- REGRA 1 (NOVO REGISTRO): O %s só come um único tipo de comida — comida é sempre apenas 'comida' (sem distinguir ração/patê/petisco) e água é sempre apenas 'agua'. Sempre que o usuário informar que o %s comeu ou bebeu água, chame registrar_consumo_pet(tipo, quantidade, unidade) com observacao vazia (ou inclua [[THOR_LOG:tipo:quantidade:unidade:]] caso esteja em modelo sem tools) e confirme APENAS o que acabou de ser dado.\n", petName, petName))
	sb.WriteString("- REGRA 2 (APAGAR REGISTRO): Se o usuário pedir para apagar/desconsiderar um lançamento errado, chame apagar_registro_pet(id) usando o [#ID] exato da lista acima (ou [[THOR_DEL:ID]]).\n")
	sb.WriteString("- REGRA 3 (CONSULTA): Se apenas perguntar como foi hoje ou a semana, responda usando EXATAMENTE os números e horários da lista acima (lembrando da regra da madrugada caso hoje recém tenha começado zerado).\n")
	return sb.String()
}

func processThorGeminiReplySplit(reply, userName string) (spoken string, summary string, changed bool) {
	changedCount := 0

	// 1. Executa exclusões via tag textual fallback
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

	// 2. Executa novas inclusões via tag textual fallback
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

	if changedCount > 0 {
		return cleaned, buildThorSummaryBlock(), true
	}
	return cleaned, "", false
}

// API REST para lançamento 1-toque no Dashboard HA ou botões Zigbee
func handleThorLogAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		http.Error(w, `{"error":"Method not allowed"}`, http.StatusMethodNotAllowed)
		return
	}

	var req struct {
		Tipo       string  `json:"tipo"`
		Quantidade float64 `json:"quantidade"`
		Unidade    string  `json:"unidade"`
		Observacao string  `json:"observacao"`
		Usuario    string  `json:"usuario"`
		Notify     *bool   `json:"notify"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, `{"error":"Invalid JSON"}`, http.StatusBadRequest)
		return
	}

	tipo := strings.ToLower(strings.TrimSpace(req.Tipo))
	if tipo != "comida" && tipo != "agua" {
		http.Error(w, `{"error":"tipo deve ser 'comida' ou 'agua'"}`, http.StatusBadRequest)
		return
	}
	if req.Quantidade <= 0 {
		http.Error(w, `{"error":"quantidade deve ser > 0"}`, http.StatusBadRequest)
		return
	}

	unidade := strings.TrimSpace(req.Unidade)
	if unidade == "" {
		if tipo == "comida" {
			unidade = "g"
		} else {
			unidade = "ml"
		}
	}
	usuario := strings.TrimSpace(req.Usuario)
	if usuario == "" {
		usuario = "Painel HA"
	}

	if err := saveThorRecord(tipo, req.Quantidade, unidade, req.Observacao, usuario); err != nil {
		http.Error(w, fmt.Sprintf(`{"error":"%v"}`, err), http.StatusInternalServerError)
		return
	}

	comidaHoje, aguaHoje, _ := getThorTodayTotals()
	petName, _, _ := getPetSettings()

	shouldNotify := true
	if req.Notify != nil {
		shouldNotify = *req.Notify
	}
	if shouldNotify {
		emoji := "🍖"
		tipoLabel := "comida"
		if tipo == "agua" {
			emoji = "💧"
			tipoLabel = "água"
		}
		msg := fmt.Sprintf("%s **+%0.f%s de %s** anotados pro **%s** via *%s*!\n📊 Hoje: **%.0fg comida** · **%.0fml água**",
			emoji, req.Quantidade, unidade, tipoLabel, petName, usuario, comidaHoje, aguaHoje)
		_, _ = sendNotificationToTargets("todos", msg)
	}

	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"success":     true,
		"comida_hoje": comidaHoje,
		"agua_hoje":   aguaHoje,
	})
}

func handleThorUndoAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		http.Error(w, `{"error":"Method not allowed"}`, http.StatusMethodNotAllowed)
		return
	}

	var req struct {
		Usuario string `json:"usuario"`
		Notify  *bool  `json:"notify"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	id, tipo, qtd, unidade, err := deleteLastTodayThorRecord()
	if err != nil {
		http.Error(w, fmt.Sprintf(`{"error":"%v"}`, err), http.StatusBadRequest)
		return
	}

	comidaHoje, aguaHoje, _ := getThorTodayTotals()
	petName, _, _ := getPetSettings()
	shouldNotify := true
	if req.Notify != nil {
		shouldNotify = *req.Notify
	}
	if shouldNotify {
		msg := fmt.Sprintf("↩️ Desfeito o último registro do **%s** (**#%d**: %.0f%s de %s).\n📊 Hoje: **%.0fg comida** · **%.0fml água**",
			petName, id, qtd, unidade, tipo, comidaHoje, aguaHoje)
		_, _ = sendNotificationToTargets("todos", msg)
	}

	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"success":     true,
		"deleted_id":  id,
		"comida_hoje": comidaHoje,
		"agua_hoje":   aguaHoje,
	})
}

func handleThorSummaryAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	petName, foodGoal, waterGoal := getPetSettings()
	comidaHoje, aguaHoje, ultimo := getThorTodayTotals()
	dias, totalComida, totalAgua := queryThorLast7Days()

	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"pet":         petName,
		"food_goal":   foodGoal,
		"water_goal":  waterGoal,
		"comida_hoje": comidaHoje,
		"agua_hoje":   aguaHoje,
		"ultimo":      ultimo,
		"extrato":     getThorTodayDetails(),
		"dias_7d":     dias,
		"total_7d":    map[string]float64{"comida": totalComida, "agua": totalAgua},
	})
}
