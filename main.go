package main

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

//go:embed dashboard.html
var dashboardHTML string

const (
	AppVersion       = "1.8.2"
	AppDeveloper     = "Jhonatan Garcia (jhona1234)"
	DefaultPort      = "8099"
	SettingsFilePath = "/data/iabot_settings.json"
	LegacyFilePath   = "/data/settings.json"
)

type TelegramUser struct {
	ChatID    string    `json:"chat_id"`
	Name      string    `json:"name"`
	Username  string    `json:"username"`
	Status    string    `json:"status"` // "admin", "allowed", "pending", "blocked"
	FirstSeen time.Time `json:"first_seen"`
	LastSeen  time.Time `json:"last_seen"`
}

type LogEntry struct {
	Timestamp string `json:"timestamp"`
	Type      string `json:"type"` // "INFO", "WARN", "MSG", "IA", "HA", "VOICE"
	Message   string `json:"message"`
}

type IABoTSettings struct {
	TelegramBotToken  string                   `json:"telegram_bot_token"`
	BotUsername       string                   `json:"bot_username"`
	AdminChatID       string                   `json:"admin_chat_id"`
	BotName           string                   `json:"bot_name"`
	EnableAI          bool                     `json:"enable_ai"`
	GeminiAPIKey      string                   `json:"gemini_api_key"`
	GeminiModel       string                   `json:"gemini_model"`
	ModelsPriority    string                   `json:"models_priority"`
	LastModelUsed     string                   `json:"last_model_used"`
	VoiceResponseMode string                   `json:"voice_response_mode"` // "auto", "always", "never"
	VoiceName         string                   `json:"voice_name"`          // "Aoede", "Kore", "Zephyr", "Leda", "Puck", "Charon", "Fenrir", "Orus"
	PetName           string                   `json:"pet_name"`
	PetFoodGoal       float64                  `json:"pet_food_goal"`
	PetWaterGoal      float64                  `json:"pet_water_goal"`
	PetDayCutoffHour  int                      `json:"pet_day_cutoff_hour"`
	SystemPrompt      string                   `json:"system_prompt"`
	TelegramUsers     map[string]*TelegramUser `json:"telegram_users"`
	UseEntityFilter   bool                     `json:"use_entity_filter"`
	AllowedEntities   []string                 `json:"allowed_entities"`
	MessagesSent      int64                    `json:"messages_sent"`
	MessagesReceived  int64                    `json:"messages_received"`
	AITokensUsed      int64                    `json:"ai_tokens_used"`
}

var (
	settingsMu sync.RWMutex
	settings   IABoTSettings
	logsMu     sync.RWMutex
	recentLogs []LogEntry

	chatHistoryMu sync.RWMutex
	chatHistory   = make(map[string][]GeminiContent)

	httpClient = &http.Client{Timeout: 45 * time.Second}

	defaultModelsPriority = []string{
		"gemini-3.5-flash-lite",
		"gemini-3.8-flash",
		"gemini-3.1-flash-lite",
		"gemma-4-31b-it",
	}

	reAction      = regexp.MustCompile(`(?i)\[ACTION:\s*([^\]]+)\]`)
	reTranscricao = regexp.MustCompile(`(?is)\[\[TRANSCRICAO:\s*([^\]]+)\]\]`)

	ttsModelsPriority = []string{
		"gemini-3.8-flash-lite-tts",
		"gemini-3.8-flash-tts",
		"gemini-3.1-flash-tts-preview",
		"gemini-2.5-flash-preview-tts",
	}

	validVoiceNames = map[string]string{
		"aoede":  "Aoede",
		"kore":   "Kore",
		"zephyr": "Zephyr",
		"leda":   "Leda",
		"puck":   "Puck",
		"charon": "Charon",
		"fenrir": "Fenrir",
		"orus":   "Orus",
	}
)

func addLog(logType, msg string) {
	log.Printf("[%s] %s", logType, msg)
	logsMu.Lock()
	defer logsMu.Unlock()
	entry := LogEntry{
		Timestamp: time.Now().Format("15:04:05"),
		Type:      logType,
		Message:   msg,
	}
	recentLogs = append([]LogEntry{entry}, recentLogs...)
	if len(recentLogs) > 100 {
		recentLogs = recentLogs[:100]
	}
}

func loadSettings() {
	settingsMu.Lock()
	defer settingsMu.Unlock()

	settings = IABoTSettings{
		BotName:           "Herbie",
		EnableAI:          true,
		GeminiModel:       "gemini-3.5-flash-lite",
		ModelsPriority:    "gemini-3.5-flash-lite, gemini-3.8-flash, gemini-3.1-flash-lite, gemma-4-31b-it",
		VoiceResponseMode: "auto",
		VoiceName:         "Fenrir",
		PetName:           "Thor",
		PetFoodGoal:       140,
		PetWaterGoal:      80,
		PetDayCutoffHour:  5,
		SystemPrompt:      "Você é o Herbie, assistente inteligente, parceiro e amigo da casa do Jhonatan e da Claudia em Canoas, RS. O mascote da casa é o Thor (um Poodle Toy). Seja humano, caloroso e bem-humorado em conversas casuais, e ágil e direto em comandos práticos e cuidados com o Thor.",
		TelegramUsers:     make(map[string]*TelegramUser),
	}

	searchPaths := []string{
		"/config/iabot_settings.json",
		"/data/iabot_settings.json",
		"/share/iabot_settings.json",
		"/data/settings.json",
		"/config/settings.json",
	}

	for _, p := range searchPaths {
		if data, err := os.ReadFile(p); err == nil && len(data) > 0 {
			var loaded IABoTSettings
			if err := json.Unmarshal(data, &loaded); err == nil {
				if loaded.TelegramBotToken != "" || loaded.GeminiAPIKey != "" {
					settings = loaded
					break
				} else if settings.TelegramBotToken == "" {
					settings = loaded
				}
			}
		}
	}

	if settings.TelegramUsers == nil {
		settings.TelegramUsers = make(map[string]*TelegramUser)
	}
	if settings.BotName == "" {
		settings.BotName = "Herbie"
	}
	if settings.VoiceResponseMode == "" {
		settings.VoiceResponseMode = "auto"
	}
	if settings.VoiceName == "" {
		settings.VoiceName = "Aoede"
	}
	if settings.GeminiModel == "" {
		settings.GeminiModel = "gemini-3.5-flash-lite"
	}
	if settings.ModelsPriority == "" {
		settings.ModelsPriority = "gemini-3.5-flash-lite, gemini-3.8-flash, gemini-3.1-flash-lite, gemma-4-31b-it"
	}
	settings.ModelsPriority, settings.GeminiModel = sanitizeModels(settings.ModelsPriority, settings.GeminiModel)
	if strings.TrimSpace(settings.PetName) == "" {
		settings.PetName = "Thor"
	}
	if settings.PetFoodGoal <= 0 {
		settings.PetFoodGoal = 140
	}
	if settings.PetWaterGoal <= 0 {
		settings.PetWaterGoal = 80
	}
	if settings.PetDayCutoffHour < 1 || settings.PetDayCutoffHour > 11 {
		settings.PetDayCutoffHour = 5
	}
}

func sanitizeModels(priorityStr, selectedModel string) (string, string) {
	isDeprecated := func(m string) bool {
		return strings.EqualFold(strings.TrimSpace(m), "gemini-2.5-flash-lite")
	}
	var kept []string
	seen := make(map[string]bool)
	for _, part := range strings.Split(priorityStr, ",") {
		m := strings.TrimSpace(part)
		if m == "" || isDeprecated(m) {
			continue
		}
		key := strings.ToLower(m)
		if !seen[key] {
			seen[key] = true
			kept = append(kept, m)
		}
	}
	if len(kept) == 0 {
		kept = append(kept, defaultModelsPriority...)
	}
	sel := strings.TrimSpace(selectedModel)
	if sel == "" || isDeprecated(sel) {
		sel = "gemini-3.5-flash-lite"
	}
	return strings.Join(kept, ", "), sel
}

func saveSettings() error {
	settingsMu.RLock()
	data, err := json.MarshalIndent(settings, "", "  ")
	settingsMu.RUnlock()
	if err != nil {
		return err
	}
	_ = os.WriteFile(SettingsFilePath, data, 0644)
	_ = os.WriteFile("/config/iabot_settings.json", data, 0644)
	_ = os.WriteFile("/share/iabot_settings.json", data, 0644)
	return nil
}

// ==========================================
// Home Assistant Supervisor API
// ==========================================

type HAEntityState struct {
	EntityID   string                 `json:"entity_id"`
	State      string                 `json:"state"`
	Attributes map[string]interface{} `json:"attributes"`
}

func getHAEntities() []HAEntityState {
	token := os.Getenv("SUPERVISOR_TOKEN")
	if token == "" {
		return nil
	}
	req, err := http.NewRequest("GET", "http://supervisor/core/api/states", nil)
	if err != nil {
		return nil
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()

	var states []HAEntityState
	_ = json.NewDecoder(resp.Body).Decode(&states)
	return states
}

func callHAService(domain, service string, data map[string]interface{}) error {
	token := os.Getenv("SUPERVISOR_TOKEN")
	if token == "" {
		return fmt.Errorf("sem permissao SUPERVISOR_TOKEN")
	}
	url := fmt.Sprintf("http://supervisor/core/api/services/%s/%s", domain, service)
	if data == nil {
		data = make(map[string]interface{})
	}
	body, _ := json.Marshal(data)
	req, err := http.NewRequest("POST", url, bytes.NewBuffer(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(b))
	}
	return nil
}

func callHAEntityService(domain, service, entityID string) error {
	return callHAService(domain, service, map[string]interface{}{"entity_id": entityID})
}

func executeActionTag(rawAction string) (string, error) {
	rawAction = strings.TrimSpace(rawAction)
	if strings.HasPrefix(strings.ToLower(rawAction), "call_service ") {
		parts := strings.SplitN(rawAction[len("call_service "):], " ", 3)
		if len(parts) >= 2 {
			domain := parts[0]
			service := parts[1]
			var data map[string]interface{}
			if len(parts) == 3 && strings.HasPrefix(strings.TrimSpace(parts[2]), "{") {
				_ = json.Unmarshal([]byte(parts[2]), &data)
			}
			if data == nil && len(parts) == 3 {
				data = map[string]interface{}{"entity_id": strings.TrimSpace(parts[2])}
			}
			return fmt.Sprintf("%s.%s", domain, service), callHAService(domain, service, data)
		}
	}

	parts := strings.Fields(rawAction)
	if len(parts) >= 2 {
		first := parts[0]
		target := parts[1]
		if strings.Contains(first, ".") {
			dp := strings.Split(first, ".")
			return first, callHAEntityService(dp[0], dp[1], target)
		}
		if first == "turn_on" || first == "turn_off" || first == "toggle" {
			domain := "homeassistant"
			if strings.Contains(target, ".") {
				domain = strings.Split(target, ".")[0]
			}
			return fmt.Sprintf("%s.%s", domain, first), callHAEntityService(domain, first, target)
		}
	}
	return rawAction, fmt.Errorf("formato de acao desconhecido: %s", rawAction)
}

func processGeminiActions(reply string) string {
	matches := reAction.FindAllString(reply, -1)
	for _, fullTag := range matches {
		inner := strings.TrimPrefix(fullTag, "[ACTION:")
		inner = strings.TrimPrefix(inner, "[action:")
		inner = strings.TrimSuffix(inner, "]")
		inner = strings.TrimSpace(inner)
		actionName, err := executeActionTag(inner)
		if err != nil {
			addLog("WARN", fmt.Sprintf("Falha ao executar ação IA [%s]: %v", inner, err))
		} else {
			addLog("HA", fmt.Sprintf("Ação executada com sucesso via IA: %s", actionName))
		}
	}
	cleanReply := reAction.ReplaceAllString(reply, "")
	reEmptyCode := regexp.MustCompile("`{1,3}[\\s\\r\\n]*`{1,3}")
	cleanReply = reEmptyCode.ReplaceAllString(cleanReply, "")
	reMultiNewlines := regexp.MustCompile(`\n{3,}`)
	cleanReply = reMultiNewlines.ReplaceAllString(cleanReply, "\n\n")
	cleanReply = strings.TrimSpace(cleanReply)
	if cleanReply == "" && len(matches) > 0 {
		return "✅ Comando executado com sucesso no Home Assistant!"
	}
	return cleanReply
}

type TunnelInfo struct {
	Status        string `json:"status"`
	PeerID        string `json:"peer_id"`
	HttpsURL      string `json:"https_url"`
	PSK           string `json:"psk"`
	ActiveStreams int64  `json:"active_streams"`
}

func getTunnelLiveStatus() *TunnelInfo {
	resp, err := httpClient.Get("http://127.0.0.1:8098/api/status")
	if err == nil {
		defer resp.Body.Close()
		var info TunnelInfo
		if err := json.NewDecoder(resp.Body).Decode(&info); err == nil && info.Status != "" {
			return &info
		}
	}

	entities := getHAEntities()
	var info *TunnelInfo
	for _, e := range entities {
		if e.EntityID == "sensor.ha_p2p_tunnel_status" {
			if info == nil {
				info = &TunnelInfo{Status: e.State}
			} else {
				info.Status = e.State
			}
			if u, ok := e.Attributes["https_url"].(string); ok && u != "" {
				info.HttpsURL = u
			}
			if id, ok := e.Attributes["peer_id"].(string); ok && id != "" {
				info.PeerID = id
			}
			if k, ok := e.Attributes["psk"].(string); ok && k != "" {
				info.PSK = k
			}
		} else if e.EntityID == "sensor.ha_p2p_tunnel_https_url" {
			if info == nil {
				info = &TunnelInfo{Status: "Online"}
			}
			if e.State != "" && e.State != "Iniciando..." && e.State != "unavailable" && e.State != "unknown" {
				info.HttpsURL = e.State
			}
		} else if e.EntityID == "sensor.ha_p2p_tunnel_peer_id" {
			if info == nil {
				info = &TunnelInfo{Status: "Online"}
			}
			if e.State != "" && e.State != "unavailable" && e.State != "unknown" {
				info.PeerID = e.State
			}
		} else if e.EntityID == "sensor.ha_p2p_tunnel_psk" {
			if info == nil {
				info = &TunnelInfo{Status: "Online"}
			}
			if e.State != "" && e.State != "Desativada" && e.State != "unavailable" && e.State != "unknown" {
				info.PSK = e.State
			}
		}
	}
	return info
}

func isEntityAllowed(entityID string) bool {
	settingsMu.RLock()
	useFilter := settings.UseEntityFilter
	allowed := settings.AllowedEntities
	settingsMu.RUnlock()

	if !useFilter {
		lower := strings.ToLower(entityID)
		if strings.Contains(lower, "display") || strings.Contains(lower, "screen") || strings.Contains(lower, "beep") {
			return false
		}
		return true
	}

	for _, id := range allowed {
		if strings.EqualFold(strings.TrimSpace(id), entityID) {
			return true
		}
	}
	return false
}

func buildHAContext() string {
	var sb strings.Builder
	sb.WriteString("\n\nESTADO ATUAL DA CASA EM TEMPO REAL:\n")

	tInfo := getTunnelLiveStatus()
	if tInfo != nil && tInfo.Status != "" {
		sb.WriteString(fmt.Sprintf("- Túnel HA P2P: %s\n", tInfo.Status))
		if tInfo.HttpsURL != "" {
			sb.WriteString(fmt.Sprintf("- Endereço HTTPS do Túnel: %s (se citar, forneça o link direto ou em [link](url))\n", tInfo.HttpsURL))
		}
		if tInfo.PeerID != "" {
			sb.WriteString(fmt.Sprintf("- Peer ID do Túnel: `%s` (OBRIGATÓRIO: cite sempre entre crases `...` para permitir cópia com 1 toque no Telegram)\n", tInfo.PeerID))
		}
		if tInfo.PSK != "" {
			sb.WriteString(fmt.Sprintf("- Senha PSK da Rede Privada: `%s` (coloque entre crases `...`)\n", tInfo.PSK))
		} else {
			sb.WriteString("- Senha PSK da Rede Privada: Desativada (Acesso livre)\n")
		}
	} else {
		sb.WriteString("- Túnel HA P2P: Offline ou não detectado.\n")
	}

	entities := getHAEntities()
	var turnedOn []string
	var allControllable []string
	for _, e := range entities {
		isLightOrSwitch := strings.HasPrefix(e.EntityID, "light.") || strings.HasPrefix(e.EntityID, "switch.") || strings.HasPrefix(e.EntityID, "fan.") || strings.HasPrefix(e.EntityID, "climate.")
		isExtra := e.EntityID == "input_boolean.modo_banho" || e.EntityID == "script.janta_do_thor"
		if !isLightOrSwitch && !isExtra {
			continue
		}
		if isLightOrSwitch && !isEntityAllowed(e.EntityID) {
			continue
		}
		fn := e.EntityID
		if n, ok := e.Attributes["friendly_name"].(string); ok && n != "" {
			fn = n
		}
		if e.State == "on" {
			turnedOn = append(turnedOn, fn)
		}
		allControllable = append(allControllable, fmt.Sprintf("%s (%s): %s", fn, e.EntityID, e.State))
	}
	if len(turnedOn) > 0 {
		sb.WriteString(fmt.Sprintf("- Dispositivos ligados na casa (%d): %s\n", len(turnedOn), strings.Join(turnedOn, ", ")))
	} else {
		sb.WriteString("- Dispositivos ligados na casa: Todos desligados no momento.\n")
	}
	if len(allControllable) > 0 {
		sb.WriteString("- Dispositivos disponíveis para você controlar:\n")
		for _, dev := range allControllable {
			sb.WriteString(fmt.Sprintf("  • %s\n", dev))
		}
	}

	// Planta Ficus (injetada sempre, independente do filtro de switches)
	var ficusHum, ficusTemp, ficusBat string
	for _, e := range entities {
		switch e.EntityID {
		case "sensor.sensor_01_umidade":
			ficusHum = e.State
		case "sensor.sensor_01_temperatura":
			ficusTemp = e.State
		case "sensor.sensor_01_bateria":
			ficusBat = e.State
		}
	}
	if ficusHum != "" || ficusTemp != "" {
		if ficusHum == "unavailable" || ficusHum == "unknown" {
			sb.WriteString("- Planta Ficus (Sala de Estar): Sensor Zigbee OFFLINE / INDISPONÍVEL no momento (pilha ou sinal precisam ser checados; NÃO invente valores).\n")
		} else {
			sb.WriteString(fmt.Sprintf("- Planta Ficus (Sala de Estar): Umidade do solo: %s%%, Temperatura do solo: %s°C, Bateria: %s%%\n", ficusHum, ficusTemp, ficusBat))
		}
	}

	// Clima de Canoas (prioriza weather.casa_2 Google Weather)
	var chosenWeather *HAEntityState
	for i := range entities {
		if entities[i].EntityID == "weather.casa_2" {
			chosenWeather = &entities[i]
			break
		}
		if chosenWeather == nil && strings.HasPrefix(entities[i].EntityID, "weather.") {
			chosenWeather = &entities[i]
		}
	}
	if chosenWeather != nil {
		sb.WriteString(fmt.Sprintf("- Clima local (%s): condição=%s, temp=%v°C, sensação=%v°C, umidade=%v%%\n",
			chosenWeather.EntityID, translateWeatherCondition(chosenWeather.State), chosenWeather.Attributes["temperature"], chosenWeather.Attributes["apparent_temperature"], chosenWeather.Attributes["humidity"]))
		if forecastBlock := getHAWeatherForecast(chosenWeather.EntityID); forecastBlock != "" {
			sb.WriteString(forecastBlock)
		}
	}

	sb.WriteString("\nINSTRUÇÕES DE VERACIDADE, ROTEAMENTO E CONTROLE:\n")
	sb.WriteString("- Nunca invente estados de sensores, clima, planta Ficus ou alimentação do pet. Use apenas o que está listado acima.\n")
	sb.WriteString("- Para controlar dispositivos da casa, use a ferramenta controlar_dispositivo_ha (ou a tag [ACTION: domain.service entity_id] caso esteja em modelo sem ferramentas).\n")
	sb.WriteString("- ROTEAMENTO DE RESPOSTA E ÁUDIO: Se o usuário pedir para responder 'aqui' ou no Telegram (ou não pedir caixa/banheiro/TV/Alexa), responda normalmente no chat sem chamar caixa_xiaomi_mdz16(acao='falar'). Se o usuário pedir para responder/falar no Nest/banheiro, na Caixa Xiaomi, na TV do Quarto (Aiwa), na TV da Sala ou na Alexa — INCLUSIVE em pedidos repetidos ou consecutivos ('fala de novo na TV', 'fala pela TV do quarto pra ela') — você DEVE OBRIGATORIAMENTE CHAMAR caixa_xiaomi_mdz16(acao='falar', destino='<destino>', texto='<sua resposta completa e natural>') em CADA turno e NUNCA afirmar que falou lá sem ter chamado a ferramenta. Devolva apenas uma confirmação curta no Telegram. Se pedir para tocar rádio/parar/volume em qualquer saída (ex.: 'toca K-LOVE 90s no banheiro'), CHAME caixa_xiaomi_mdz16 com o destino exato.\n")
	sb.WriteString("- Você não possui delay/sleep no chat; execute ações imediatas.\n")

	sb.WriteString(buildThorContext())
	sb.WriteString(buildSmartCartContext(entities))
	sb.WriteString(buildAntigravityContext())
	return sb.String()
}

type weatherForecastItem struct {
	Datetime                 string  `json:"datetime"`
	Condition                string  `json:"condition"`
	Temperature              float64 `json:"temperature"`
	TempLow                  float64 `json:"templow"`
	PrecipitationProbability float64 `json:"precipitation_probability"`
	Precipitation            float64 `json:"precipitation"`
	Humidity                 float64 `json:"humidity"`
	WindSpeed                float64 `json:"wind_speed"`
}

var (
	weatherForecastMu    sync.Mutex
	weatherForecastCache string
	weatherForecastEnt   string
	weatherForecastAt    time.Time
)

func translateWeatherCondition(cond string) string {
	switch strings.ToLower(strings.TrimSpace(cond)) {
	case "sunny":
		return "ensolarado"
	case "clear-night":
		return "noite limpa"
	case "partlycloudy":
		return "parcialmente nublado"
	case "cloudy":
		return "nublado"
	case "rainy":
		return "chuva"
	case "pouring":
		return "chuva forte"
	case "lightning", "lightning-rainy":
		return "tempestade"
	case "fog":
		return "neblina"
	case "windy", "windy-variant":
		return "ventania"
	default:
		return cond
	}
}

func formatWeatherForecastLines(forecasts []weatherForecastItem) string {
	if len(forecasts) == 0 {
		return ""
	}
	weekdays := []string{"Dom", "Seg", "Ter", "Qua", "Qui", "Sex", "Sáb"}
	var sb strings.Builder
	sb.WriteString("- Previsão do tempo próximos dias:\n")
	limit := len(forecasts)
	if limit > 7 {
		limit = 7
	}
	for i := 0; i < limit; i++ {
		f := forecasts[i]
		label := f.Datetime
		if t, err := time.Parse(time.RFC3339, f.Datetime); err == nil {
			tLoc := t.In(time.FixedZone("BRT", -3*3600))
			label = fmt.Sprintf("%s %02d/%02d", weekdays[tLoc.Weekday()], tLoc.Day(), tLoc.Month())
		} else if len(f.Datetime) >= 10 {
			if t, err := time.Parse("2006-01-02", f.Datetime[:10]); err == nil {
				label = fmt.Sprintf("%s %02d/%02d", weekdays[t.Weekday()], t.Day(), t.Month())
			}
		}
		sb.WriteString(fmt.Sprintf("  • %s: %s, mín %.0f°C / máx %.0f°C", label, translateWeatherCondition(f.Condition), f.TempLow, f.Temperature))
		if f.PrecipitationProbability > 0 || f.Precipitation > 0 {
			sb.WriteString(fmt.Sprintf(", chuva %.0f%% (%.1fmm)", f.PrecipitationProbability, f.Precipitation))
		}
		sb.WriteString("\n")
	}
	return sb.String()
}

func getHAWeatherForecast(entityID string) string {
	if strings.TrimSpace(entityID) == "" {
		return ""
	}
	weatherForecastMu.Lock()
	if weatherForecastEnt == entityID && weatherForecastCache != "" && time.Since(weatherForecastAt) < 15*time.Minute {
		cached := weatherForecastCache
		weatherForecastMu.Unlock()
		return cached
	}
	weatherForecastMu.Unlock()

	token := os.Getenv("SUPERVISOR_TOKEN")
	if token == "" {
		return ""
	}

	payload, _ := json.Marshal(map[string]interface{}{
		"entity_id": entityID,
		"type":      "daily",
	})
	req, err := http.NewRequest("POST", "http://supervisor/core/api/services/weather/get_forecasts?return_response=true", bytes.NewBuffer(payload))
	if err != nil {
		return ""
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	req = req.WithContext(ctx)

	resp, err := httpClient.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return ""
	}

	var raw struct {
		ServiceResponse map[string]struct {
			Forecast []weatherForecastItem `json:"forecast"`
		} `json:"service_response"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return ""
	}
	entry, ok := raw.ServiceResponse[entityID]
	if !ok || len(entry.Forecast) == 0 {
		return ""
	}

	formatted := formatWeatherForecastLines(entry.Forecast)
	weatherForecastMu.Lock()
	weatherForecastEnt = entityID
	weatherForecastCache = formatted
	weatherForecastAt = time.Now()
	weatherForecastMu.Unlock()
	return formatted
}

func tryControlDevice(text string) (string, bool) {
	textLower := strings.ToLower(strings.TrimSpace(text))
	isTurnOn := strings.HasPrefix(textLower, "ligar ") || strings.HasPrefix(textLower, "acender ") || strings.HasPrefix(textLower, "liga ") || strings.HasPrefix(textLower, "ativa ")
	isTurnOff := strings.HasPrefix(textLower, "desligar ") || strings.HasPrefix(textLower, "apagar ") || strings.HasPrefix(textLower, "desliga ") || strings.HasPrefix(textLower, "desativa ")

	if !isTurnOn && !isTurnOff {
		return "", false
	}

	var targetName string
	if isTurnOn {
		for _, prefix := range []string{"ligar o ", "ligar a ", "ligar ", "acender o ", "acender a ", "acender ", "liga o ", "liga a ", "liga "} {
			if strings.HasPrefix(textLower, prefix) {
				targetName = strings.TrimSpace(textLower[len(prefix):])
				break
			}
		}
	} else {
		for _, prefix := range []string{"desligar o ", "desligar a ", "desligar ", "apagar o ", "apagar a ", "apagar ", "desliga o ", "desliga a ", "desliga "} {
			if strings.HasPrefix(textLower, prefix) {
				targetName = strings.TrimSpace(textLower[len(prefix):])
				break
			}
		}
	}

	if targetName == "" {
		return "", false
	}

	entities := getHAEntities()
	var matchedEntity *HAEntityState
	for _, e := range entities {
		if !strings.HasPrefix(e.EntityID, "light.") && !strings.HasPrefix(e.EntityID, "switch.") && !strings.HasPrefix(e.EntityID, "fan.") {
			continue
		}
		if !isEntityAllowed(e.EntityID) {
			continue
		}
		fn := ""
		if n, ok := e.Attributes["friendly_name"].(string); ok {
			fn = strings.ToLower(n)
		}
		id := strings.ToLower(e.EntityID)

		if strings.EqualFold(fn, targetName) || strings.EqualFold(id, targetName) || strings.Contains(fn, targetName) || strings.Contains(id, targetName) {
			matchedEntity = &e
			break
		}
	}

	if matchedEntity != nil {
		parts := strings.Split(matchedEntity.EntityID, ".")
		domain := parts[0]
		action := "turn_on"
		actionLabel := "Liguei"
		if isTurnOff {
			action = "turn_off"
			actionLabel = "Desliguei"
		}
		err := callHAEntityService(domain, action, matchedEntity.EntityID)
		friendlyName := matchedEntity.EntityID
		if fn, ok := matchedEntity.Attributes["friendly_name"].(string); ok && fn != "" {
			friendlyName = fn
		}
		if err != nil {
			addLog("WARN", fmt.Sprintf("Erro ao controlar %s: %v", matchedEntity.EntityID, err))
			return fmt.Sprintf("⚠️ Erro ao tentar controlar %s: %v", friendlyName, err), true
		}
		addLog("HA", fmt.Sprintf("%s dispositivo %s via Telegram", actionLabel, matchedEntity.EntityID))
		return fmt.Sprintf("✅ <b>%s</b> o dispositivo: <b>%s</b>", actionLabel, html.EscapeString(friendlyName)), true
	}

	return "", false
}

func callSupervisorService(domain, service string, data map[string]interface{}) {
	token := os.Getenv("SUPERVISOR_TOKEN")
	if token == "" {
		return
	}
	url := fmt.Sprintf("http://supervisor/core/api/services/%s/%s", domain, service)
	payload, _ := json.Marshal(data)
	req, err := http.NewRequest("POST", url, bytes.NewBuffer(payload))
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

func updateSupervisorSensor() {
	token := os.Getenv("SUPERVISOR_TOKEN")
	if token == "" {
		return
	}

	settingsMu.RLock()
	activeCount := 0
	pendingCount := 0
	for _, u := range settings.TelegramUsers {
		if u.Status == "admin" || u.Status == "allowed" {
			activeCount++
		} else if u.Status == "pending" {
			pendingCount++
		}
	}
	botName := settings.BotName
	model := settings.GeminiModel
	voiceName := settings.VoiceName
	sent := settings.MessagesSent
	recv := settings.MessagesReceived
	aiEnabled := settings.EnableAI
	settingsMu.RUnlock()

	body := map[string]interface{}{
		"state": "Online",
		"attributes": map[string]interface{}{
			"friendly_name":     "IABoT Status",
			"icon":              "mdi:robot-happy",
			"bot_name":          botName,
			"active_users":      activeCount,
			"pending_users":     pendingCount,
			"messages_sent":     sent,
			"messages_received": recv,
			"ai_model":          model,
			"voice_name":        voiceName,
			"ai_enabled":        aiEnabled,
			"version":           AppVersion,
		},
	}
	payload, _ := json.Marshal(body)
	req, err := http.NewRequest("POST", "http://supervisor/core/api/states/sensor.iabot_status", bytes.NewBuffer(payload))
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

// ==========================================
// Telegram API & Audio Voice Engine
// ==========================================

type InlineKeyboardButton struct {
	Text         string `json:"text"`
	CallbackData string `json:"callback_data,omitempty"`
	URL          string `json:"url,omitempty"`
}

type InlineKeyboardMarkup struct {
	InlineKeyboard [][]InlineKeyboardButton `json:"inline_keyboard"`
}

var (
	reCodeBlock        = regexp.MustCompile("(?s)```(?:[a-zA-Z0-9_-]+)?\\n?(.*?)```")
	reInlineCode       = regexp.MustCompile("`([^`\\n]+)`")
	reBold             = regexp.MustCompile(`(?s)\*\*(.+?)\*\*`)
	reItalicStar       = regexp.MustCompile(`(?s)\*([^*\n]+?)\*`)
	reItalicUnderscore = regexp.MustCompile(`(?s)_([^\n_]+?)_`)
	reMarkdownLink     = regexp.MustCompile(`\[([^\]]+)\]\((https?://[^\s)]+)\)`)
	rePeerID           = regexp.MustCompile(`\b(12D3Koo[1-9A-HJ-NP-Za-km-z]{40,50})\b`)
	reExistingHTML     = regexp.MustCompile(`(?i)</?(?:b|i|u|s|code|pre|blockquote)\b[^>]*>|<a\s+[^>]*>|</a>`)
	reHTMLTagStrip     = regexp.MustCompile(`<a\s+(?:[^>]*?\s+)?href="([^"]*)"[^>]*>(.*?)</a>`)
)

func fetchBotInfo(token string) {
	if token == "" {
		return
	}
	urlMe := fmt.Sprintf("https://api.telegram.org/bot%s/getMe", token)
	resp, err := httpClient.Get(urlMe)
	if err == nil {
		defer resp.Body.Close()
		var res struct {
			OK     bool `json:"ok"`
			Result struct {
				FirstName string `json:"first_name"`
				Username  string `json:"username"`
			} `json:"result"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&res); err == nil && res.OK {
			settingsMu.Lock()
			settings.BotUsername = res.Result.Username
			if (settings.BotName == "" || settings.BotName == "Herbie") && res.Result.FirstName != "" {
				settings.BotName = res.Result.FirstName
			}
			settingsMu.Unlock()
			_ = saveSettings()
		}
	}

	commandsPayload, _ := json.Marshal(map[string]interface{}{
		"commands": []map[string]string{
			{"command": "voz", "description": "Escolher voz (Aoede, Puck, etc.) e modo áudio/texto"},
			{"command": "thor", "description": "Resumo diário/semanal do Thor ou /thor apagar ID"},
			{"command": "status", "description": "Ver luzes ligadas e status do sistema"},
			{"command": "tunel", "description": "Ver link HTTPS e Peer ID do túnel P2P"},
			{"command": "usuarios", "description": "Gerenciar usuários autorizados (Admin)"},
			{"command": "ajuda", "description": "Listar comandos disponíveis"},
		},
	})
	urlCmds := fmt.Sprintf("https://api.telegram.org/bot%s/setMyCommands", token)
	cmdResp, cmdErr := httpClient.Post(urlCmds, "application/json", bytes.NewBuffer(commandsPayload))
	if cmdErr == nil {
		_ = cmdResp.Body.Close()
	}
}

func formatTelegramHTML(text string) string {
	if text == "" {
		return ""
	}

	var codeBlocks []string
	text = reCodeBlock.ReplaceAllStringFunc(text, func(m string) string {
		sub := reCodeBlock.FindStringSubmatch(m)
		if len(sub) > 1 {
			codeBlocks = append(codeBlocks, "<pre><code>"+html.EscapeString(sub[1])+"</code></pre>")
			return fmt.Sprintf("XCIABOTCB%dX", len(codeBlocks)-1)
		}
		return m
	})

	var inlineCodes []string
	text = reInlineCode.ReplaceAllStringFunc(text, func(m string) string {
		sub := reInlineCode.FindStringSubmatch(m)
		if len(sub) > 1 {
			inlineCodes = append(inlineCodes, "<code>"+html.EscapeString(sub[1])+"</code>")
			return fmt.Sprintf("XCIABOTIC%dX", len(inlineCodes)-1)
		}
		return m
	})

	text = rePeerID.ReplaceAllStringFunc(text, func(m string) string {
		inlineCodes = append(inlineCodes, "<code>"+html.EscapeString(m)+"</code>")
		return fmt.Sprintf("XCIABOTIC%dX", len(inlineCodes)-1)
	})

	var links []string
	text = reMarkdownLink.ReplaceAllStringFunc(text, func(m string) string {
		sub := reMarkdownLink.FindStringSubmatch(m)
		if len(sub) == 3 {
			linkText := html.EscapeString(sub[1])
			linkURL := html.EscapeString(sub[2])
			links = append(links, fmt.Sprintf("<a href=\"%s\">%s</a>", linkURL, linkText))
			return fmt.Sprintf("XCIABOTLK%dX", len(links)-1)
		}
		return m
	})

	var existingTags []string
	text = reExistingHTML.ReplaceAllStringFunc(text, func(m string) string {
		existingTags = append(existingTags, m)
		return fmt.Sprintf("XCIABOTHT%dX", len(existingTags)-1)
	})

	text = html.EscapeString(text)
	text = reBold.ReplaceAllString(text, "<b>$1</b>")
	text = reItalicStar.ReplaceAllString(text, "<i>$1</i>")
	text = reItalicUnderscore.ReplaceAllString(text, "<i>$1</i>")

	for idx, cb := range codeBlocks {
		text = strings.ReplaceAll(text, fmt.Sprintf("XCIABOTCB%dX", idx), cb)
	}
	for idx, ic := range inlineCodes {
		text = strings.ReplaceAll(text, fmt.Sprintf("XCIABOTIC%dX", idx), ic)
	}
	for idx, lk := range links {
		text = strings.ReplaceAll(text, fmt.Sprintf("XCIABOTLK%dX", idx), lk)
	}
	for idx, ht := range existingTags {
		text = strings.ReplaceAll(text, fmt.Sprintf("XCIABOTHT%dX", idx), ht)
	}

	return text
}

func stripHTMLTags(s string) string {
	s = strings.ReplaceAll(s, "<b>", "")
	s = strings.ReplaceAll(s, "</b>", "")
	s = strings.ReplaceAll(s, "<i>", "")
	s = strings.ReplaceAll(s, "</i>", "")
	s = strings.ReplaceAll(s, "<code>", "")
	s = strings.ReplaceAll(s, "</code>", "")
	s = strings.ReplaceAll(s, "<pre>", "")
	s = strings.ReplaceAll(s, "</pre>", "")
	s = reHTMLTagStrip.ReplaceAllString(s, "$2 ($1)")
	return html.UnescapeString(s)
}

func sendTelegramMessage(token, chatID, text string, markup *InlineKeyboardMarkup) error {
	if token == "" || chatID == "" {
		return fmt.Errorf("token ou chat_id vazio")
	}

	body := map[string]interface{}{
		"chat_id":    chatID,
		"text":       text,
		"parse_mode": "HTML",
	}
	if markup != nil {
		body["reply_markup"] = markup
	}

	payload, _ := json.Marshal(body)
	url := fmt.Sprintf("https://api.telegram.org/bot%s/sendMessage", token)
	resp, err := httpClient.Post(url, "application/json", bytes.NewBuffer(payload))
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBytes, _ := io.ReadAll(resp.Body)
		fallbackBody := map[string]interface{}{
			"chat_id": chatID,
			"text":    stripHTMLTags(text),
		}
		if markup != nil {
			fallbackBody["reply_markup"] = markup
		}
		fbPayload, _ := json.Marshal(fallbackBody)
		fbResp, fbErr := httpClient.Post(url, "application/json", bytes.NewBuffer(fbPayload))
		if fbErr == nil {
			defer fbResp.Body.Close()
			if fbResp.StatusCode == http.StatusOK {
				settingsMu.Lock()
				settings.MessagesSent++
				settingsMu.Unlock()
				return nil
			}
		}
		return fmt.Errorf("telegram status %d: %s", resp.StatusCode, string(respBytes))
	}

	settingsMu.Lock()
	settings.MessagesSent++
	settingsMu.Unlock()
	return nil
}

func pcmToWav(pcm []byte, sampleRate int, channels int, bitsPerSample int) []byte {
	byteRate := sampleRate * channels * (bitsPerSample / 8)
	blockAlign := channels * (bitsPerSample / 8)
	dataSize := len(pcm)
	chunkSize := 36 + dataSize

	buf := new(bytes.Buffer)
	buf.WriteString("RIFF")
	_ = binary.Write(buf, binary.LittleEndian, uint32(chunkSize))
	buf.WriteString("WAVE")
	buf.WriteString("fmt ")
	_ = binary.Write(buf, binary.LittleEndian, uint32(16))
	_ = binary.Write(buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(buf, binary.LittleEndian, uint16(channels))
	_ = binary.Write(buf, binary.LittleEndian, uint32(sampleRate))
	_ = binary.Write(buf, binary.LittleEndian, uint32(byteRate))
	_ = binary.Write(buf, binary.LittleEndian, uint16(blockAlign))
	_ = binary.Write(buf, binary.LittleEndian, uint16(bitsPerSample))
	buf.WriteString("data")
	_ = binary.Write(buf, binary.LittleEndian, uint32(dataSize))
	buf.Write(pcm)
	return buf.Bytes()
}

func extractGeminiPCM(raw []byte, mime string) ([]byte, int, int) {
	rate := 24000
	channels := 1
	var pcm []byte

	if len(raw) >= 12 && string(raw[0:4]) == "RIFF" && string(raw[8:12]) == "WAVE" {
		offset := 12
		for offset+8 <= len(raw) {
			chunkID := string(raw[offset : offset+4])
			chunkSize := int(binary.LittleEndian.Uint32(raw[offset+4 : offset+8]))
			bodyStart := offset + 8
			avail := len(raw) - bodyStart
			if chunkSize > avail {
				chunkSize = avail
			}
			if chunkID == "fmt " && chunkSize >= 16 {
				if ch := int(binary.LittleEndian.Uint16(raw[bodyStart+2 : bodyStart+4])); ch > 0 {
					channels = ch
				}
				if sr := int(binary.LittleEndian.Uint32(raw[bodyStart+4 : bodyStart+8])); sr > 0 {
					rate = sr
				}
			} else if chunkID == "data" {
				pcm = raw[bodyStart : bodyStart+chunkSize]
				break
			}
			step := chunkSize
			if step%2 != 0 {
				step++
			}
			offset = bodyStart + step
		}
	} else {
		pcm = raw
		lowerMime := strings.ToLower(mime)
		if idx := strings.Index(lowerMime, "rate="); idx >= 0 {
			rest := lowerMime[idx+5:]
			end := 0
			for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
				end++
			}
			if end > 0 {
				if parsed, err := strconv.Atoi(rest[:end]); err == nil && parsed > 0 {
					rate = parsed
				}
			}
		}
	}

	if len(pcm)%2 != 0 {
		pcm = pcm[:len(pcm)-1]
	}
	return pcm, rate, channels
}

func generateTTSAudio(text string) ([]byte, error) {
	cleanText := stripHTMLTags(text)
	cleanText = strings.ReplaceAll(cleanText, "*", "")
	cleanText = strings.ReplaceAll(cleanText, "`", "")
	cleanText = strings.ReplaceAll(cleanText, "#", "")
	cleanText = strings.ReplaceAll(cleanText, "_", " ")
	cleanText = reTranscricao.ReplaceAllString(cleanText, "")
	cleanText = strings.TrimSpace(cleanText)

	runes := []rune(cleanText)
	if len(runes) > 650 {
		cut := string(runes[:650])
		if idx := strings.LastIndexAny(cut, ".!?"); idx > 150 {
			cleanText = strings.TrimSpace(cut[:idx+1])
		} else {
			cleanText = strings.TrimSpace(cut)
		}
	}

	settingsMu.RLock()
	apiKey := settings.GeminiAPIKey
	voiceName := settings.VoiceName
	settingsMu.RUnlock()

	if voiceName == "" {
		voiceName = "Aoede"
	}

	// 1. Tenta em cascata os 4 modelos TTS do Gemini (totalizando 40 áudios/dia na conta gratuita)
	if apiKey != "" {
		ttsReqBody := map[string]interface{}{
			"contents": []map[string]interface{}{
				{
					"parts": []map[string]string{
						{"text": cleanText},
					},
				},
			},
			"generationConfig": map[string]interface{}{
				"responseModalities": []string{"AUDIO"},
				"speechConfig": map[string]interface{}{
					"voiceConfig": map[string]interface{}{
						"prebuiltVoiceConfig": map[string]interface{}{
							"voiceName": voiceName,
						},
					},
				},
			},
		}

		payload, _ := json.Marshal(ttsReqBody)
		for _, ttsModel := range ttsModelsPriority {
			geminiTTSURL := fmt.Sprintf("https://generativelanguage.googleapis.com/v1beta/models/%s:generateContent", ttsModel)
			req, reqErr := http.NewRequest("POST", geminiTTSURL, bytes.NewBuffer(payload))
			if reqErr != nil {
				continue
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("x-goog-api-key", apiKey)
			resp, err := httpClient.Do(req)
			if err != nil {
				continue
			}

			var gResp struct {
				Candidates []struct {
					Content struct {
						Parts []struct {
							InlineData *struct {
								MimeType string `json:"mimeType"`
								Data     string `json:"data"`
							} `json:"inlineData"`
						} `json:"parts"`
					} `json:"content"`
				} `json:"candidates"`
				Error *struct {
					Message string `json:"message"`
				} `json:"error"`
			}
			decErr := json.NewDecoder(resp.Body).Decode(&gResp)
			_ = resp.Body.Close()

			if decErr != nil || gResp.Error != nil || len(gResp.Candidates) == 0 {
				continue
			}

			for _, p := range gResp.Candidates[0].Content.Parts {
				if p.InlineData != nil && p.InlineData.Data != "" {
					if decoded, b64Err := base64.StdEncoding.DecodeString(p.InlineData.Data); b64Err == nil && len(decoded) > 0 {
						pcmBytes, sampleRate, channels := extractGeminiPCM(decoded, p.InlineData.MimeType)
						if len(pcmBytes) == 0 {
							continue
						}
						wavBytes := pcmToWav(pcmBytes, sampleRate, channels, 16)
						// Reamostra para 48kHz (Opus nativo), remove apenas ruído residual do final com fade-out suave de 40ms e adiciona 250ms de silêncio final (evita corte/chiado no Telegram e DLNA)
						cmd := exec.Command(
							"ffmpeg", "-y", "-f", "wav", "-i", "pipe:0",
							"-af", "aresample=48000,highpass=f=50,areverse,silenceremove=start_periods=1:start_duration=0.02:start_threshold=-46dB,afade=t=in:st=0:d=0.04,areverse,apad=pad_dur=0.25",
							"-c:a", "libopus", "-b:a", "48k", "-f", "ogg", "pipe:1",
						)
						cmd.Stdin = bytes.NewReader(wavBytes)
						var oggOut bytes.Buffer
						var ffErrBuf bytes.Buffer
						cmd.Stdout = &oggOut
						cmd.Stderr = &ffErrBuf
						if ffErr := cmd.Run(); ffErr == nil && oggOut.Len() > 0 {
							addLog("VOICE", fmt.Sprintf("Áudio gerado via [%s] (voz: %s)", ttsModel, voiceName))
							return oggOut.Bytes(), nil
						}
						addLog("WARN", fmt.Sprintf("Falha no ffmpeg TTS (%s); usando fallback de voz.", strings.TrimSpace(ffErrBuf.String())))
						break
					}
				}
			}
		}
	}

	// 2. Fallback automático caso exceda a cota diária dos 4 modelos TTS
	fallbackRunes := []rune(cleanText)
	if len(fallbackRunes) > 200 {
		cleanText = string(fallbackRunes[:200])
	}
	ttsURL := fmt.Sprintf("https://translate.google.com/translate_tts?ie=UTF-8&tl=pt-BR&client=tw-ob&q=%s", url.QueryEscape(cleanText))
	req, err := http.NewRequest("GET", ttsURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0")
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("tts status %d", resp.StatusCode)
	}

	return io.ReadAll(resp.Body)
}

func sendTelegramVoice(token, chatID string, audioBytes []byte, caption string) error {
	var b bytes.Buffer
	w := multipart.NewWriter(&b)

	_ = w.WriteField("chat_id", chatID)
	if caption != "" {
		_ = w.WriteField("caption", caption)
	}

	fileName := "voice.mp3"
	if len(audioBytes) >= 4 && string(audioBytes[:4]) == "OggS" {
		fileName = "voice.ogg"
	}

	part, err := w.CreateFormFile("voice", fileName)
	if err != nil {
		return err
	}
	_, err = part.Write(audioBytes)
	if err != nil {
		return err
	}

	err = w.Close()
	if err != nil {
		return err
	}

	url := fmt.Sprintf("https://api.telegram.org/bot%s/sendVoice", token)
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
		return fmt.Errorf("telegram voice status %d: %s", resp.StatusCode, string(respBytes))
	}

	settingsMu.Lock()
	settings.MessagesSent++
	settingsMu.Unlock()
	return nil
}

func downloadTelegramFile(token, fileID string) ([]byte, error) {
	urlPath := fmt.Sprintf("https://api.telegram.org/bot%s/getFile?file_id=%s", token, fileID)
	resp, err := httpClient.Get(urlPath)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var getFileResp struct {
		OK     bool `json:"ok"`
		Result struct {
			FilePath string `json:"file_path"`
		} `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&getFileResp); err != nil {
		return nil, err
	}

	downloadURL := fmt.Sprintf("https://api.telegram.org/file/bot%s/%s", token, getFileResp.Result.FilePath)
	fileResp, err := httpClient.Get(downloadURL)
	if err != nil {
		return nil, err
	}
	defer fileResp.Body.Close()

	return io.ReadAll(fileResp.Body)
}

func answerCallbackQuery(token, callbackID, text string) {
	url := fmt.Sprintf("https://api.telegram.org/bot%s/answerCallbackQuery", token)
	payload, _ := json.Marshal(map[string]string{
		"callback_query_id": callbackID,
		"text":              text,
	})
	resp, err := httpClient.Post(url, "application/json", bytes.NewBuffer(payload))
	if err == nil {
		_ = resp.Body.Close()
	}
}

// ==========================================
// Gemini AI Engine com Multimodal e Fallback Silencioso
// ==========================================

type InlineDataPart struct {
	MimeType string `json:"mimeType"`
	Data     string `json:"data"`
}

type GeminiFunctionCall struct {
	Name string                 `json:"name"`
	Args map[string]interface{} `json:"args"`
}

type GeminiFunctionResp struct {
	Name     string                 `json:"name"`
	Response map[string]interface{} `json:"response"`
}

type GeminiPart struct {
	Text             string              `json:"text,omitempty"`
	InlineData       *InlineDataPart     `json:"inlineData,omitempty"`
	FunctionCall     *GeminiFunctionCall `json:"functionCall,omitempty"`
	FunctionResponse *GeminiFunctionResp `json:"functionResponse,omitempty"`
	ThoughtSignature string              `json:"thoughtSignature,omitempty"`
}

type GeminiContent struct {
	Role  string       `json:"role"`
	Parts []GeminiPart `json:"parts"`
}

type GeminiFunctionDecl struct {
	Name        string                 `json:"name"`
	Description string                 `json:"description"`
	Parameters  map[string]interface{} `json:"parameters"`
}

type GeminiTool struct {
	FunctionDeclarations []GeminiFunctionDecl `json:"functionDeclarations"`
}

type GeminiRequest struct {
	Contents          []GeminiContent        `json:"contents"`
	SystemInstruction *GeminiContent         `json:"systemInstruction,omitempty"`
	Tools             []GeminiTool           `json:"tools,omitempty"`
	GenerationConfig  map[string]interface{} `json:"generationConfig,omitempty"`
}

type GeminiResponse struct {
	Candidates []struct {
		Content struct {
			Parts []GeminiPart `json:"parts"`
		} `json:"content"`
	} `json:"candidates"`
	UsageMetadata struct {
		TotalTokenCount int64 `json:"totalTokenCount"`
	} `json:"usageMetadata"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

type GeminiCallResult struct {
	SpokenText        string
	Transcript        string
	ThorChanged       bool
	AudioSpokenByTool bool
	AudioTargetLabel  string
	ModelUsed         string
	TokensUsed        int64
}

func buildGeminiTools(petName string) []GeminiTool {
	return []GeminiTool{
		{
			FunctionDeclarations: []GeminiFunctionDecl{
				{
					Name:        "registrar_consumo_pet",
					Description: fmt.Sprintf("Registra no banco SQLite que o %s comeu comida (em g) ou bebeu água (em ml). O pet só come um tipo de comida, então comida é comida e água é água. Se o usuário informar comida E água na mesma frase, chame esta função duas vezes.", petName),
					Parameters: map[string]interface{}{
						"type": "OBJECT",
						"properties": map[string]interface{}{
							"tipo": map[string]interface{}{
								"type":        "STRING",
								"enum":        []string{"comida", "agua"},
								"description": "Use 'comida' para comida ou 'agua' para água. O pet só come um tipo de comida, então comida é sempre 'comida'.",
							},
							"quantidade": map[string]interface{}{
								"type":        "NUMBER",
								"description": "Quantidade numérica consumida (ex: 26, 15, 5).",
							},
							"unidade": map[string]interface{}{
								"type":        "STRING",
								"enum":        []string{"g", "ml"},
								"description": "Use 'g' para comida e 'ml' para água.",
							},
							"data": map[string]interface{}{
								"type":        "STRING",
								"description": "Opcional. Data retroativa no formato YYYY-MM-DD apenas se o usuário pedir explicitamente para lançar em um dia anterior já fechado (ex.: 'ontem' após as 05h). Deixe vazio para lançamentos atuais (entre 00h e 04h59 o sistema já conta automaticamente no dia anterior).",
							},
						},
						"required": []string{"tipo", "quantidade", "unidade"},
					},
				},
				{
					Name:        "apagar_registro_pet",
					Description: fmt.Sprintf("Remove do banco SQLite um lançamento errado do %s usando o número ID da lista [#ID].", petName),
					Parameters: map[string]interface{}{
						"type": "OBJECT",
						"properties": map[string]interface{}{
							"id": map[string]interface{}{
								"type":        "INTEGER",
								"description": "ID numérico do registro a apagar (ex: 43).",
							},
						},
						"required": []string{"id"},
					},
				},
				{
					Name:        "controlar_dispositivo_ha",
					Description: "Aciona dispositivos reais da casa no Home Assistant (luzes, switches, ar, script.janta_do_thor, input_boolean.modo_banho).",
					Parameters: map[string]interface{}{
						"type": "OBJECT",
						"properties": map[string]interface{}{
							"domain": map[string]interface{}{
								"type":        "STRING",
								"description": "Domínio do HA (light, switch, climate, script, input_boolean, fan).",
							},
							"service": map[string]interface{}{
								"type":        "STRING",
								"description": "Serviço do HA (turn_on, turn_off, toggle).",
							},
							"entity_id": map[string]interface{}{
								"type":        "STRING",
								"description": "entity_id exata da lista de dispositivos disponíveis.",
							},
						},
						"required": []string{"domain", "service", "entity_id"},
					},
				},
				{
					Name:        "caixa_xiaomi_mdz16",
					Description: "Controla o Centro de Áudio da casa: Caixa Xiaomi (sala), Google Nest (banheiro), TV do Quarto, TV da Sala, grupos sincronizados (Caixa + Banheiro, Todas) e avisos na Alexa (Echo Dot). Use SEMPRE que o usuário pedir para falar/avisar, tocar rádio, parar ou ajustar volume em qualquer caixa, banheiro, TV ou Alexa. Para responder pela caixa/banheiro/Alexa, use acao='falar' com o texto COMPLETO da resposta e escolha 'destino'.",
					Parameters: map[string]interface{}{
						"type": "OBJECT",
						"properties": map[string]interface{}{
							"acao": map[string]interface{}{
								"type":        "STRING",
								"enum":        []string{"falar", "tocar_radio", "parar", "volume"},
								"description": "Ação no Centro de Áudio: 'falar' (fala texto em voz alta / aviso), 'tocar_radio' (toca rádio favorita ou URL), 'parar' (stop), 'volume' (ajusta 0..100).",
							},
							"destino": map[string]interface{}{
								"type":        "STRING",
								"description": "Saída de áudio desejada (padrão: 'Caixa Xiaomi'). Valores válidos (também aceita vários separados por vírgula, ex: 'Caixa Xiaomi, Banheiro (Nest)'): 'Caixa Xiaomi', 'Banheiro (Nest)', 'TV do Quarto', 'TV da Sala', 'Caixa + Banheiro', 'Todas', 'Alexa (Echo Dot)', 'Todas + Alexa'.",
							},
							"texto": map[string]interface{}{
								"type":        "STRING",
								"description": "Texto completo para falar (quando acao='falar').",
							},
							"radio": map[string]interface{}{
								"type":        "STRING",
								"enum":        mdz16FavoriteNames(),
								"description": "Nome exato da rádio favorita (quando acao='tocar_radio'). Prefira este campo em vez de 'url'.",
							},
							"url": map[string]interface{}{
								"type":        "STRING",
								"description": "URL HTTP/HTTPS informada diretamente pelo usuário (quando acao='tocar_radio' e não estiver na lista de favoritas).",
							},
							"volume": map[string]interface{}{
								"type":        "NUMBER",
								"description": "Volume de 0 a 100 (quando acao='volume').",
							},
						},
						"required": []string{"acao"},
					},
				},
				{
					Name:        "lista_compras",
					Description: "Gerencia a Lista de Compras Inteligente (SmartCart): adiciona itens à lista, consulta o que falta comprar, mostra itens vencendo/para repor e histórico de preços por mercado/dia da semana.",
					Parameters: map[string]interface{}{
						"type": "OBJECT",
						"properties": map[string]interface{}{
							"acao": map[string]interface{}{
								"type":        "STRING",
								"enum":        []string{"adicionar", "listar", "sugestoes", "historico_item", "link"},
								"description": "Ação: 'adicionar' coloca itens na lista; 'listar' vê a lista atual; 'sugestoes' mostra itens vencendo e gastos; 'historico_item' consulta menor preço/duração de um item; 'link' retorna o link HTTPS externo do SmartCart.",
							},
							"item": map[string]interface{}{
								"type":        "STRING",
								"description": "Nome do item (ex: 'Café', 'Leite').",
							},
							"itens": map[string]interface{}{
								"type":        "STRING",
								"description": "Vários itens separados por vírgula (ex: 'Arroz, Feijão, Ovos').",
							},
							"quantidade": map[string]interface{}{
								"type":        "NUMBER",
								"description": "Quantidade planejada (padrão 1).",
							},
							"unidade": map[string]interface{}{
								"type":        "STRING",
								"description": "Unidade opcional (un, kg, g, L, ml, pct).",
							},
						},
						"required": []string{"acao"},
					},
				},
			},
		},
	}
}

func executeGeminiFunctionCall(fc *GeminiFunctionCall, userName string) (map[string]interface{}, bool, string) {
	if fc == nil {
		return map[string]interface{}{"ok": false, "error": "nil call"}, false, ""
	}
	switch fc.Name {
	case "registrar_consumo_pet":
		tipo, _ := fc.Args["tipo"].(string)
		tipo = strings.ToLower(strings.TrimSpace(tipo))
		if tipo != "comida" && tipo != "agua" {
			return map[string]interface{}{"ok": false, "error": "tipo inválido"}, false, ""
		}
		var qtd float64
		switch v := fc.Args["quantidade"].(type) {
		case float64:
			qtd = v
		case int:
			qtd = float64(v)
		case string:
			qtd, _ = strconv.ParseFloat(strings.ReplaceAll(v, ",", "."), 64)
		}
		unidade, _ := fc.Args["unidade"].(string)
		if unidade == "" {
			if tipo == "agua" {
				unidade = "ml"
			} else {
				unidade = "g"
			}
		}
		if qtd <= 0 {
			return map[string]interface{}{"ok": false, "error": "quantidade inválida"}, false, ""
		}
		targetDate, _ := fc.Args["data"].(string)
		if err := saveThorRecordAt(tipo, qtd, unidade, "", userName, targetDate); err != nil {
			return map[string]interface{}{"ok": false, "error": err.Error()}, false, ""
		}
		diaRef := resolveThorTargetDate(targetDate)
		comidaHoje, aguaHoje, _ := getThorTodayTotals()
		res := map[string]interface{}{
			"ok":             true,
			"registrado":     fmt.Sprintf("%.0f%s de %s", qtd, unidade, tipo),
			"dia_referencia": diaRef,
			"comida_hoje":    comidaHoje,
			"agua_hoje":      aguaHoje,
		}
		if diaRef != thorLogicalToday() {
			comidaDia, aguaDia := getThorDateTotals(diaRef)
			res["comida_dia"] = comidaDia
			res["agua_dia"] = aguaDia
		}
		return res, true, fmt.Sprintf("%.0f%s de %s", qtd, unidade, tipo)

	case "apagar_registro_pet":
		var id int
		switch v := fc.Args["id"].(type) {
		case float64:
			id = int(v)
		case int:
			id = v
		case string:
			id, _ = strconv.Atoi(strings.TrimPrefix(v, "#"))
		}
		if id <= 0 {
			return map[string]interface{}{"ok": false, "error": "id inválido"}, false, ""
		}
		if err := deleteThorRecord(id); err != nil {
			return map[string]interface{}{"ok": false, "error": err.Error()}, false, ""
		}
		comidaHoje, aguaHoje, _ := getThorTodayTotals()
		return map[string]interface{}{
			"ok":          true,
			"apagado_id":  id,
			"comida_hoje": comidaHoje,
			"agua_hoje":   aguaHoje,
		}, true, fmt.Sprintf("registro #%d removido", id)

	case "controlar_dispositivo_ha":
		domain, _ := fc.Args["domain"].(string)
		service, _ := fc.Args["service"].(string)
		entityID, _ := fc.Args["entity_id"].(string)
		domain = strings.TrimSpace(domain)
		service = strings.TrimSpace(service)
		entityID = strings.TrimSpace(entityID)
		if domain == "" || service == "" || entityID == "" {
			return map[string]interface{}{"ok": false, "error": "parâmetros incompletos"}, false, ""
		}
		if (domain == "light" || domain == "switch" || domain == "fan" || domain == "climate") && !isEntityAllowed(entityID) {
			return map[string]interface{}{"ok": false, "error": "entidade fora da lista permitida"}, false, ""
		}
		if err := callHAEntityService(domain, service, entityID); err != nil {
			addLog("WARN", fmt.Sprintf("Falha tool HA [%s.%s %s]: %v", domain, service, entityID, err))
			return map[string]interface{}{"ok": false, "error": err.Error()}, false, ""
		}
		addLog("HA", fmt.Sprintf("Executado via Tool Calling: %s.%s -> %s", domain, service, entityID))
		return map[string]interface{}{"ok": true, "entity_id": entityID, "service": domain + "." + service}, false, entityID

	case "caixa_xiaomi_mdz16":
		acao, _ := fc.Args["acao"].(string)
		acao = strings.ToLower(strings.TrimSpace(acao))
		destino, _ := fc.Args["destino"].(string)
		switch acao {
		case "falar":
			texto, _ := fc.Args["texto"].(string)
			texto = strings.TrimSpace(texto)
			if texto == "" {
				return map[string]interface{}{"ok": false, "error": "texto vazio para falar"}, false, ""
			}
			mdz16Mu.Lock()
			mdz16LastAction = time.Now()
			mdz16Mu.Unlock()
			go func(t, d string) {
				if n, err := speakTextOnTarget(t, d); err != nil {
					addLog("WARN", fmt.Sprintf("Erro ao falar no Centro de Áudio via Herbie: %v", err))
				} else {
					addLog("VOICE", fmt.Sprintf("Resposta falada via Herbie (%s | %d bytes MP3)", d, n))
				}
			}(texto, destino)
			return map[string]interface{}{"ok": true, "acao": "falar", "destino": destino, "status": "falando na saída"}, false, "Áudio falar"
		case "tocar_radio":
			radioName, _ := fc.Args["radio"].(string)
			radioURL, _ := fc.Args["url"].(string)
			if strings.TrimSpace(radioName) != "" {
				if resolved, ok := findMDZ16Favorite(radioName); ok {
					radioURL = resolved
				} else if strings.TrimSpace(radioURL) == "" {
					return map[string]interface{}{"ok": false, "error": fmt.Sprintf("rádio favorita '%s' não encontrada", radioName)}, false, ""
				}
			}
			if err := startRadioOnTarget(radioURL, destino); err != nil {
				return map[string]interface{}{"ok": false, "error": err.Error()}, false, ""
			}
			return map[string]interface{}{"ok": true, "acao": "tocar_radio", "url": radioURL, "radio": radioName, "destino": destino}, false, "Áudio rádio"
		case "parar":
			if err := stopAudioOnTarget(destino); err != nil {
				return map[string]interface{}{"ok": false, "error": err.Error()}, false, ""
			}
			return map[string]interface{}{"ok": true, "acao": "parar", "destino": destino}, false, "Áudio stop"
		case "volume":
			var vol float64
			switch v := fc.Args["volume"].(type) {
			case float64:
				vol = v
			case int:
				vol = float64(v)
			case string:
				vol, _ = strconv.ParseFloat(strings.TrimSpace(v), 64)
			}
			vInt := int(vol)
			if err := setVolumeOnTarget(vInt, destino); err != nil {
				return map[string]interface{}{"ok": false, "error": err.Error()}, false, ""
			}
			return map[string]interface{}{"ok": true, "acao": "volume", "volume": vInt, "destino": destino}, false, fmt.Sprintf("Volume %d%%", vInt)
		default:
			return map[string]interface{}{"ok": false, "error": "acao inválida para caixa_xiaomi_mdz16"}, false, ""
		}

	case "lista_compras":
		return executeSmartCartTool(fc.Args)
	}
	return map[string]interface{}{"ok": false, "error": "função desconhecida"}, false, ""
}

func getModelsToTry(selectedModel, priorityStr string) []string {
	var models []string
	if priorityStr != "" {
		for _, m := range strings.Split(priorityStr, ",") {
			m = strings.TrimSpace(m)
			if m != "" {
				models = append(models, m)
			}
		}
	}
	if len(models) == 0 {
		models = defaultModelsPriority
	}
	if selectedModel != "" {
		filtered := []string{selectedModel}
		for _, m := range models {
			if m != selectedModel {
				filtered = append(filtered, m)
			}
		}
		return filtered
	}
	return models
}

func postGeminiWithTimeout(ctx context.Context, modelName, apiKey string, reqBody GeminiRequest) (*GeminiResponse, error) {
	payload, _ := json.Marshal(reqBody)
	endpoint := fmt.Sprintf("https://generativelanguage.googleapis.com/v1beta/models/%s:generateContent", modelName)
	req, err := http.NewRequestWithContext(ctx, "POST", endpoint, bytes.NewBuffer(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", apiKey)
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var geminiResp GeminiResponse
	if decErr := json.NewDecoder(resp.Body).Decode(&geminiResp); decErr != nil {
		return nil, decErr
	}
	if geminiResp.Error != nil {
		return nil, fmt.Errorf("%s", geminiResp.Error.Message)
	}
	return &geminiResp, nil
}

func callModelWithRetry(modelName, apiKey string, reqBody GeminiRequest, timeout time.Duration) (*GeminiResponse, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	resp, err := postGeminiWithTimeout(ctx, modelName, apiKey, reqBody)
	cancel()
	if err == nil {
		return resp, nil
	}

	lowErr := strings.ToLower(err.Error())
	if reqBody.GenerationConfig != nil && strings.Contains(lowErr, "thinking") {
		retryBody := reqBody
		retryBody.GenerationConfig = nil
		ctx2, cancel2 := context.WithTimeout(context.Background(), timeout)
		resp2, err2 := postGeminiWithTimeout(ctx2, modelName, apiKey, retryBody)
		cancel2()
		return resp2, err2
	}

	if strings.Contains(lowErr, "high demand") ||
		strings.Contains(lowErr, "overloaded") ||
		strings.Contains(lowErr, "503") ||
		strings.Contains(lowErr, "unavailable") ||
		strings.Contains(lowErr, "429") {
		time.Sleep(2 * time.Second)
		ctx2, cancel2 := context.WithTimeout(context.Background(), timeout)
		resp2, err2 := postGeminiWithTimeout(ctx2, modelName, apiKey, reqBody)
		cancel2()
		return resp2, err2
	}

	return nil, err
}

func callGeminiAI(userChatID, userName, userPrompt string, audioBytes []byte) (GeminiCallResult, error) {
	settingsMu.RLock()
	apiKey := settings.GeminiAPIKey
	selectedModel := settings.GeminiModel
	priorityStr := settings.ModelsPriority
	sysPrompt := settings.SystemPrompt
	settingsMu.RUnlock()

	petName, _, _ := getPetSettings()

	if apiKey == "" {
		return GeminiCallResult{SpokenText: "🤖 A IA está desativada ou a chave do Gemini ainda não foi configurada no painel do IABoT."}, nil
	}

	hasAudio := len(audioBytes) > 0
	var currentUserParts []GeminiPart
	if hasAudio {
		currentUserParts = append(currentUserParts, GeminiPart{
			InlineData: &InlineDataPart{
				MimeType: "audio/ogg",
				Data:     base64.StdEncoding.EncodeToString(audioBytes),
			},
		})
		currentUserParts = append(currentUserParts, GeminiPart{
			Text: fmt.Sprintf("Ouça com atenção esta mensagem de voz enviada por %s. Se for um bate-papo casual, história pessoal, comentário do dia a dia ou sobre família, responda de forma calorosa, humana, empática e parceira, como um grande amigo da casa. Se o usuário pedir para falar/responder em uma caixa (ex: 'responde no Nest', 'fala na caixa Xiaomi', 'avisa na Alexa'), chame caixa_xiaomi_mdz16(acao='falar', destino='...', texto='<resposta completa>') e responda curto no Telegram; se disser 'responde aqui' ou não citar caixa, responda normalmente no Telegram. Se houver pedido para tocar rádio, controlar dispositivos ou registrar/consultar alimentação do %s, execute imediatamente as ferramentas correspondentes e confirme com simpatia. Ao final da sua resposta, inclua ocultamente a tag [[TRANSCRICAO: <resumo fiel do que foi falado no áudio>]].", userName, petName),
		})
	} else {
		currentUserParts = append(currentUserParts, GeminiPart{Text: userPrompt})
	}

	chatHistoryMu.RLock()
	baseHistory := make([]GeminiContent, len(chatHistory[userChatID]))
	copy(baseHistory, chatHistory[userChatID])
	chatHistoryMu.RUnlock()

	callContents := append(baseHistory, GeminiContent{
		Role:  "user",
		Parts: currentUserParts,
	})

	modelsToTry := getModelsToTry(selectedModel, priorityStr)

	haContext := buildHAContext()
	fullSystemPrompt := sysPrompt + haContext
	if strings.TrimSpace(userName) != "" {
		fullSystemPrompt += fmt.Sprintf("\n\nINTERLOCUTOR ATUAL:\n- Quem está falando com você nesta conversa é: %s (Chat ID: %s). Trate esta pessoa pelo nome dela (%s) e NUNCA a confunda com outro morador da casa.\n", userName, userChatID, userName)
	}

	tools := buildGeminiTools(petName)
	timeoutPerModel := 25 * time.Second
	if hasAudio {
		timeoutPerModel = 40 * time.Second
	}

	var lastErr error
	for _, modelName := range modelsToTry {
		lowModel := strings.ToLower(modelName)
		isGemma := strings.HasPrefix(lowModel, "gemma")
		if hasAudio && isGemma {
			continue
		}

		turnContents := make([]GeminiContent, len(callContents))
		copy(turnContents, callContents)

		var reqBody GeminiRequest
		if isGemma {
			if len(turnContents) > 0 {
				firstParts := append([]GeminiPart{{Text: "INSTRUÇÕES DO SISTEMA:\n" + fullSystemPrompt + "\n\nMENSAGEM DO USUÁRIO:\n"}}, turnContents[0].Parts...)
				turnContents[0] = GeminiContent{
					Role:  turnContents[0].Role,
					Parts: firstParts,
				}
			}
			reqBody = GeminiRequest{Contents: turnContents}
		} else {
			reqBody = GeminiRequest{
				Contents: turnContents,
				SystemInstruction: &GeminiContent{
					Role:  "system",
					Parts: []GeminiPart{{Text: fullSystemPrompt}},
				},
				Tools: tools,
			}
			if strings.HasPrefix(lowModel, "gemini-3") || strings.HasPrefix(lowModel, "gemini-4") {
				reqBody.GenerationConfig = map[string]interface{}{
					"thinkingConfig": map[string]interface{}{
						"thinkingLevel": "low",
					},
				}
			}
		}

		geminiResp, err := callModelWithRetry(modelName, apiKey, reqBody, timeoutPerModel)
		if err != nil {
			lastErr = err
			addLog("WARN", fmt.Sprintf("Modelo %s falhou/cota (%v). Alternando imediatamente...", modelName, err))
			continue
		}

		if len(geminiResp.Candidates) == 0 || len(geminiResp.Candidates[0].Content.Parts) == 0 {
			continue
		}

		totalTokens := geminiResp.UsageMetadata.TotalTokenCount
		respParts := geminiResp.Candidates[0].Content.Parts

		var funcCalls []GeminiPart
		var textPieces []string
		for _, p := range respParts {
			if p.FunctionCall != nil {
				funcCalls = append(funcCalls, p)
			}
			if strings.TrimSpace(p.Text) != "" {
				textPieces = append(textPieces, p.Text)
			}
		}

		thorChanged := false
		audioSpokenByTool := false
		audioTargetLabel := ""
		var executedSummary []string

		// Roundtrip de Function Calling nativo (até 1 turno de execução)
		if len(funcCalls) > 0 {
			var funcRespParts []GeminiPart
			for _, fcPart := range funcCalls {
				resMap, changed, label := executeGeminiFunctionCall(fcPart.FunctionCall, userName)
				if changed {
					thorChanged = true
				}
				if fcPart.FunctionCall != nil && fcPart.FunctionCall.Name == "caixa_xiaomi_mdz16" {
					acaoArg, _ := fcPart.FunctionCall.Args["acao"].(string)
					if strings.EqualFold(strings.TrimSpace(acaoArg), "falar") {
						if okVal, _ := resMap["ok"].(bool); okVal {
							audioSpokenByTool = true
							if dst, _ := fcPart.FunctionCall.Args["destino"].(string); strings.TrimSpace(dst) != "" {
								audioTargetLabel = strings.TrimSpace(dst)
							} else {
								audioTargetLabel = "Caixa Xiaomi"
							}
						}
					}
				}
				if label != "" {
					executedSummary = append(executedSummary, label)
				}
				funcRespParts = append(funcRespParts, GeminiPart{
					FunctionResponse: &GeminiFunctionResp{
						Name:     fcPart.FunctionCall.Name,
						Response: resMap,
					},
				})
			}

			turnContents = append(turnContents, GeminiContent{
				Role:  "model",
				Parts: respParts,
			})
			turnContents = append(turnContents, GeminiContent{
				Role:  "user",
				Parts: funcRespParts,
			})

			reqBody.Contents = turnContents
			geminiResp2, err2 := callModelWithRetry(modelName, apiKey, reqBody, timeoutPerModel)
			if err2 == nil && len(geminiResp2.Candidates) > 0 {
				totalTokens += geminiResp2.UsageMetadata.TotalTokenCount
				textPieces = nil
				for _, p := range geminiResp2.Candidates[0].Content.Parts {
					if strings.TrimSpace(p.Text) != "" {
						textPieces = append(textPieces, p.Text)
					}
				}
			}
		}

		replyText := strings.TrimSpace(strings.Join(textPieces, "\n"))
		if replyText == "" && len(executedSummary) > 0 {
			replyText = fmt.Sprintf("Prontinho, %s! Já deixei anotado/executado aqui: %s.", userName, strings.Join(executedSummary, ", "))
		}

		transcript := ""
		if m := reTranscricao.FindStringSubmatch(replyText); len(m) == 2 {
			transcript = strings.TrimSpace(m[1])
		}
		replyText = strings.TrimSpace(reTranscricao.ReplaceAllString(replyText, ""))

		histUserText := userPrompt
		if hasAudio {
			if transcript != "" {
				histUserText = "[Áudio]: " + transcript
			} else {
				histUserText = "[Mensagem de voz enviada]"
			}
		}

		modelHistText := replyText
		if len(executedSummary) > 0 {
			modelHistText = fmt.Sprintf("[Ferramentas executadas: %s]\n%s", strings.Join(executedSummary, "; "), replyText)
		}

		chatHistoryMu.Lock()
		newHist := append(baseHistory,
			GeminiContent{Role: "user", Parts: []GeminiPart{{Text: histUserText}}},
			GeminiContent{Role: "model", Parts: []GeminiPart{{Text: modelHistText}}},
		)
		if len(newHist) > 12 {
			newHist = newHist[len(newHist)-12:]
		}
		chatHistory[userChatID] = newHist
		chatHistoryMu.Unlock()

		settingsMu.Lock()
		settings.AITokensUsed += totalTokens
		settings.LastModelUsed = modelName
		settingsMu.Unlock()

		addLog("IA", fmt.Sprintf("Resposta gerada via [%s] (%d tokens)", modelName, totalTokens))
		return GeminiCallResult{
			SpokenText:        replyText,
			Transcript:        transcript,
			ThorChanged:       thorChanged,
			AudioSpokenByTool: audioSpokenByTool,
			AudioTargetLabel:  audioTargetLabel,
			ModelUsed:         modelName,
			TokensUsed:        totalTokens,
		}, nil
	}

	addLog("WARN", fmt.Sprintf("Todos os modelos da fila falharam: %v", lastErr))
	if lastErr != nil {
		errStr := strings.ToLower(lastErr.Error())
		if strings.Contains(errStr, "api key") || strings.Contains(errStr, "api_key") || strings.Contains(errStr, "not valid") {
			return GeminiCallResult{SpokenText: "⚠️ A chave da API do Gemini configurada é inválida ou expirou. Por favor, acesse o painel do IABoT e salve uma chave válida do Google AI Studio."}, nil
		}
	}
	return GeminiCallResult{SpokenText: "⚠️ O Gemini (Google) está lento/sobrecarregado agora e não respondeu a tempo. Tenta de novo em 1 minutinho?"}, nil
}

// ==========================================
// Telegram Polling
// ==========================================

type TelegramVoice struct {
	FileID   string `json:"file_id"`
	Duration int    `json:"duration"`
	MimeType string `json:"mime_type"`
}

type TelegramUpdate struct {
	UpdateID int `json:"update_id"`
	Message  *struct {
		MessageID int `json:"message_id"`
		From      struct {
			ID        int64  `json:"id"`
			FirstName string `json:"first_name"`
			LastName  string `json:"last_name"`
			Username  string `json:"username"`
		} `json:"from"`
		Chat struct {
			ID   int64  `json:"id"`
			Type string `json:"type"`
		} `json:"chat"`
		Text  string         `json:"text"`
		Voice *TelegramVoice `json:"voice"`
		Date  int64          `json:"date"`
	} `json:"message"`
	CallbackQuery *struct {
		ID   string `json:"id"`
		From struct {
			ID        int64  `json:"id"`
			FirstName string `json:"first_name"`
			Username  string `json:"username"`
		} `json:"from"`
		Data string `json:"data"`
	} `json:"callback_query"`
}

func startTelegramPolling(ctx context.Context) {
	offset := 0
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		settingsMu.RLock()
		token := settings.TelegramBotToken
		settingsMu.RUnlock()

		if token == "" {
			time.Sleep(3 * time.Second)
			continue
		}

		url := fmt.Sprintf("https://api.telegram.org/bot%s/getUpdates?offset=%d&timeout=25", token, offset)
		resp, err := httpClient.Get(url)
		if err != nil {
			time.Sleep(3 * time.Second)
			continue
		}

		var result struct {
			OK     bool             `json:"ok"`
			Result []TelegramUpdate `json:"result"`
		}
		err = json.NewDecoder(resp.Body).Decode(&result)
		resp.Body.Close()

		if err != nil || !result.OK {
			time.Sleep(3 * time.Second)
			continue
		}

		for _, up := range result.Result {
			if up.UpdateID >= offset {
				offset = up.UpdateID + 1
			}

			if up.CallbackQuery != nil {
				handleCallbackQuery(token, up.CallbackQuery)
				continue
			}

			if up.Message != nil && (up.Message.Text != "" || up.Message.Voice != nil) {
				handleIncomingMessage(token, up.Message)
			}
		}
	}
}

func handleCallbackQuery(token string, cb *struct {
	ID   string `json:"id"`
	From struct {
		ID        int64  `json:"id"`
		FirstName string `json:"first_name"`
		Username  string `json:"username"`
	} `json:"from"`
	Data string `json:"data"`
}) {
	callerID := fmt.Sprintf("%d", cb.From.ID)
	settingsMu.RLock()
	adminID := settings.AdminChatID
	callerUser, callerExists := settings.TelegramUsers[callerID]
	isAuthorized := (callerID == adminID) || (callerExists && (callerUser.Status == "admin" || callerUser.Status == "allowed"))
	settingsMu.RUnlock()

	if strings.HasPrefix(cb.Data, "voice_mode:") {
		if !isAuthorized {
			answerCallbackQuery(token, cb.ID, "Acesso não autorizado.")
			return
		}
		mode := strings.TrimPrefix(cb.Data, "voice_mode:")
		var label string
		switch mode {
		case "auto":
			label = "🎙️ Automático (Áudio se mandar áudio)"
		case "always":
			label = "🔊 Sempre Áudio"
		case "never":
			label = "💬 Sempre Texto"
		default:
			answerCallbackQuery(token, cb.ID, "Modo inválido.")
			return
		}

		settingsMu.Lock()
		settings.VoiceResponseMode = mode
		settingsMu.Unlock()
		_ = saveSettings()

		addLog("INFO", fmt.Sprintf("Modo de voz alterado para [%s] via Telegram (%s)", mode, callerID))
		answerCallbackQuery(token, cb.ID, "Modo atualizado!")
		_ = sendTelegramMessage(token, callerID, fmt.Sprintf("✅ <b>Modo de resposta atualizado:</b>\n%s", label), nil)
		return
	}

	if strings.HasPrefix(cb.Data, "voice_name:") {
		if !isAuthorized {
			answerCallbackQuery(token, cb.ID, "Acesso não autorizado.")
			return
		}
		rawName := strings.ToLower(strings.TrimPrefix(cb.Data, "voice_name:"))
		properName, ok := validVoiceNames[rawName]
		if !ok {
			answerCallbackQuery(token, cb.ID, "Voz inválida.")
			return
		}

		settingsMu.Lock()
		settings.VoiceName = properName
		settingsMu.Unlock()
		_ = saveSettings()
		updateSupervisorSensor()

		addLog("INFO", fmt.Sprintf("Voz do Gemini alterada para [%s] via Telegram (%s)", properName, callerID))
		answerCallbackQuery(token, cb.ID, "Voz alterada para "+properName+"!")
		_ = sendTelegramMessage(token, callerID, fmt.Sprintf("🗣️ <b>Voz do assistente alterada para:</b> <b>%s</b>", properName), nil)
		return
	}

	if callerID != adminID {
		answerCallbackQuery(token, cb.ID, "Apenas o Administrador pode executar esta ação.")
		return
	}

	parts := strings.Split(cb.Data, ":")
	if len(parts) == 2 {
		action := parts[0]
		targetCID := parts[1]

		settingsMu.Lock()
		u, exists := settings.TelegramUsers[targetCID]
		if exists {
			if action == "auth_allow" {
				u.Status = "allowed"
				settingsMu.Unlock()
				_ = saveSettings()
				answerCallbackQuery(token, cb.ID, fmt.Sprintf("✅ %s foi autorizado!", u.Name))
				sendTelegramMessage(token, adminID, fmt.Sprintf("✅ <b>Usuário Autorizado com Sucesso:</b> %s (<code>%s</code>)", html.EscapeString(u.Name), targetCID), nil)
				sendTelegramMessage(token, targetCID, "🎉 <b>Acesso Concedido!</b>\n\nO Administrador aprovou seu acesso. Agora você pode conversar com o assistente da casa!", nil)
				addLog("INFO", fmt.Sprintf("Usuário %s (%s) aprovado pelo Admin", u.Name, targetCID))
				updateSupervisorSensor()
				return
			} else if action == "auth_block" {
				u.Status = "blocked"
				settingsMu.Unlock()
				_ = saveSettings()
				answerCallbackQuery(token, cb.ID, fmt.Sprintf("❌ %s foi bloqueado.", u.Name))
				sendTelegramMessage(token, adminID, fmt.Sprintf("❌ <b>Usuário Bloqueado:</b> %s (<code>%s</code>)", html.EscapeString(u.Name), targetCID), nil)
				addLog("WARN", fmt.Sprintf("Usuário %s (%s) bloqueado pelo Admin", u.Name, targetCID))
				updateSupervisorSensor()
				return
			}
		}
		settingsMu.Unlock()
	}
	answerCallbackQuery(token, cb.ID, "Ação processada.")
}

func handleIncomingMessage(token string, msg *struct {
	MessageID int `json:"message_id"`
	From      struct {
		ID        int64  `json:"id"`
		FirstName string `json:"first_name"`
		LastName  string `json:"last_name"`
		Username  string `json:"username"`
	} `json:"from"`
	Chat struct {
		ID   int64  `json:"id"`
		Type string `json:"type"`
	} `json:"chat"`
	Text  string         `json:"text"`
	Voice *TelegramVoice `json:"voice"`
	Date  int64          `json:"date"`
}) {
	userChatID := fmt.Sprintf("%d", msg.Chat.ID)
	userName := strings.TrimSpace(msg.From.FirstName + " " + msg.From.LastName)
	if userName == "" {
		userName = msg.From.Username
	}
	if userName == "" {
		userName = fmt.Sprintf("Usuário %s", userChatID)
	}

	isVoiceInput := (msg.Voice != nil)
	text := strings.TrimSpace(msg.Text)

	settingsMu.Lock()
	settings.MessagesReceived++
	adminChatID := settings.AdminChatID
	botName := settings.BotName
	enableAI := settings.EnableAI
	voiceMode := settings.VoiceResponseMode
	currentVoice := settings.VoiceName

	if adminChatID == "" {
		settings.AdminChatID = userChatID
		adminChatID = userChatID
		settings.TelegramUsers[userChatID] = &TelegramUser{
			ChatID:    userChatID,
			Name:      userName,
			Username:  msg.From.Username,
			Status:    "admin",
			FirstSeen: time.Now(),
			LastSeen:  time.Now(),
		}
		settingsMu.Unlock()
		_ = saveSettings()
		addLog("INFO", fmt.Sprintf("Novo Administrador configurado: %s (%s)", userName, userChatID))
		welcomeAdmin := fmt.Sprintf("👑 <b>Bem-vindo, Administrador!</b>\n\nVocê é o administrador principal do <b>%s</b>.\n\nComandos disponíveis:\n• <code>/voz</code> - Escolher voz e modo áudio/texto\n• <code>/thor</code> - Resumo de comida e água do Thor\n• <code>/status</code> - Ver status e luzes ligadas\n• <code>/usuarios</code> - Listar usuários autorizados", botName)
		sendTelegramMessage(token, userChatID, welcomeAdmin, nil)
		updateSupervisorSensor()
		return
	}

	user, exists := settings.TelegramUsers[userChatID]
	if !exists {
		user = &TelegramUser{
			ChatID:    userChatID,
			Name:      userName,
			Username:  msg.From.Username,
			Status:    "pending",
			FirstSeen: time.Now(),
			LastSeen:  time.Now(),
		}
		settings.TelegramUsers[userChatID] = user
		settingsMu.Unlock()
		_ = saveSettings()

		addLog("WARN", fmt.Sprintf("Nova solicitação de acesso: %s (%s)", userName, userChatID))

		pendingMsg := fmt.Sprintf("🔒 <b>Acesso Pendente</b>\n\nOlá <b>%s</b>! Este bot é privado da residência.\nSua solicitação de acesso foi enviada ao administrador.", html.EscapeString(userName))
		sendTelegramMessage(token, userChatID, pendingMsg, nil)

		adminAlert := fmt.Sprintf("🚨 <b>Nova Solicitação de Acesso ao %s!</b>\n\n<b>Nome:</b> %s\n<b>Chat ID:</b> <code>%s</code>\n<b>Username:</b> @%s",
			botName, html.EscapeString(userName), userChatID, html.EscapeString(msg.From.Username))

		markup := &InlineKeyboardMarkup{
			InlineKeyboard: [][]InlineKeyboardButton{
				{
					{Text: "✅ Autorizar", CallbackData: "auth_allow:" + userChatID},
					{Text: "❌ Bloquear", CallbackData: "auth_block:" + userChatID},
				},
			},
		}
		sendTelegramMessage(token, adminChatID, adminAlert, markup)

		callSupervisorService("persistent_notification", "create", map[string]interface{}{
			"title":           fmt.Sprintf("🚨 Novo Usuário Telegram: %s", userName),
			"message":         fmt.Sprintf("O usuário **%s** (Chat ID: `%s`) solicitou acesso ao Telegram Bot. Acesse o painel do IABoT para aprovar.", userName, userChatID),
			"notification_id": "iabot_user_" + userChatID,
		})

		updateSupervisorSensor()
		return
	}

	user.LastSeen = time.Now()
	userStatus := user.Status
	if strings.TrimSpace(user.Name) != "" {
		userName = strings.TrimSpace(user.Name)
	}
	settingsMu.Unlock()

	if userStatus == "blocked" {
		sendTelegramMessage(token, userChatID, "🚫 Seu acesso está bloqueado pelo administrador.", nil)
		return
	}

	if userStatus == "pending" {
		sendTelegramMessage(token, userChatID, "⏳ Seu acesso ainda está aguardando aprovação do administrador.", nil)
		return
	}

	isAdmin := (userStatus == "admin" || userChatID == adminChatID)

	if isAdmin && strings.HasPrefix(text, "/aprovar") {
		parts := strings.Fields(text)
		if len(parts) < 2 {
			sendTelegramMessage(token, userChatID, "ℹ️ <b>Uso:</b> <code>/aprovar &lt;chat_id&gt; [Nome]</code>", nil)
			return
		}
		targetCID := parts[1]
		customName := ""
		if len(parts) > 2 {
			customName = strings.Join(parts[2:], " ")
		}

		settingsMu.Lock()
		u, exists := settings.TelegramUsers[targetCID]
		if !exists {
			u = &TelegramUser{
				ChatID:    targetCID,
				Name:      customName,
				Status:    "allowed",
				FirstSeen: time.Now(),
				LastSeen:  time.Now(),
			}
			settings.TelegramUsers[targetCID] = u
		} else {
			u.Status = "allowed"
			if customName != "" {
				u.Name = customName
			}
		}
		settingsMu.Unlock()
		_ = saveSettings()

		sendTelegramMessage(token, userChatID, fmt.Sprintf("✅ Usuário <code>%s</code> aprovado com sucesso!", targetCID), nil)
		sendTelegramMessage(token, targetCID, "🎉 <b>Acesso Concedido!</b>\nO Administrador aprovou seu acesso. Agora você pode conversar com o bot!", nil)
		updateSupervisorSensor()
		return
	}

	if isAdmin && strings.HasPrefix(text, "/bloquear") {
		parts := strings.Fields(text)
		if len(parts) < 2 {
			sendTelegramMessage(token, userChatID, "ℹ️ <b>Uso:</b> <code>/bloquear &lt;chat_id&gt;</code>", nil)
			return
		}
		targetCID := parts[1]
		if targetCID == adminChatID {
			sendTelegramMessage(token, userChatID, "⚠️ Você não pode bloquear o administrador principal.", nil)
			return
		}

		settingsMu.Lock()
		if u, exists := settings.TelegramUsers[targetCID]; exists {
			u.Status = "blocked"
		}
		settingsMu.Unlock()
		_ = saveSettings()

		sendTelegramMessage(token, userChatID, fmt.Sprintf("❌ Usuário <code>%s</code> foi bloqueado.", targetCID), nil)
		updateSupervisorSensor()
		return
	}

	if isAdmin && text == "/usuarios" {
		settingsMu.RLock()
		var sb strings.Builder
		sb.WriteString("👥 <b>Usuários Registrados:</b>\n\n")
		for cid, u := range settings.TelegramUsers {
			icon := "👤"
			if u.Status == "admin" {
				icon = "👑"
			} else if u.Status == "allowed" {
				icon = "✅"
			} else if u.Status == "pending" {
				icon = "⏳"
			} else if u.Status == "blocked" {
				icon = "🚫"
			}
			sb.WriteString(fmt.Sprintf("%s <b>%s</b> (@%s)\nID: <code>%s</code> | Status: %s\n\n", icon, html.EscapeString(u.Name), html.EscapeString(u.Username), cid, u.Status))
		}
		settingsMu.RUnlock()
		sendTelegramMessage(token, userChatID, sb.String(), nil)
		return
	}

	if text == "/start" || text == "/ajuda" {
		reply := fmt.Sprintf("👋 <b>Olá, %s!</b>\n\nEu sou o <b>%s</b>, assistente inteligente da casa.\nVocê pode:\n• Escolher voz ou modo áudio/texto: <code>/voz</code> (ou <code>/audio</code> / <code>/texto</code>)\n• Comandar a casa: <i>\"ligar luz da sala\"</i>, <i>\"apagar abajur\"</i>\n• Ver resumo do Thor (7 dias): <code>/thor</code>\n• Ver status da casa: <code>/status</code>\n• Ver túnel P2P e links: <code>/tunel</code>", html.EscapeString(userName), botName)
		sendTelegramMessage(token, userChatID, reply, nil)
		return
	}

	// Controle de Modo de Voz e Seleção de Voz diretamente no Telegram
	cmdLower := strings.ToLower(strings.TrimSpace(text))
	if cmdLower == "/voz" || cmdLower == "/audio" || cmdLower == "/áudio" || cmdLower == "/texto" ||
		strings.HasPrefix(cmdLower, "/voz ") {

		if strings.HasPrefix(cmdLower, "/voz ") {
			arg := strings.TrimSpace(strings.TrimPrefix(cmdLower, "/voz "))
			if properName, ok := validVoiceNames[arg]; ok {
				settingsMu.Lock()
				settings.VoiceName = properName
				settingsMu.Unlock()
				_ = saveSettings()
				updateSupervisorSensor()
				addLog("INFO", fmt.Sprintf("Voz alterada para [%s] por %s", properName, userName))
				sendTelegramMessage(token, userChatID, fmt.Sprintf("🗣️ <b>Voz alterada para:</b> <b>%s</b>", properName), nil)
				return
			}
		}

		newMode := ""
		newLabel := ""

		switch cmdLower {
		case "/audio", "/áudio", "/voz audio", "/voz áudio", "/voz sempre":
			newMode = "always"
			newLabel = "🔊 Sempre Áudio"
		case "/texto", "/voz texto", "/voz nunca":
			newMode = "never"
			newLabel = "💬 Sempre Texto"
		case "/voz auto", "/voz automatico", "/voz automático":
			newMode = "auto"
			newLabel = "🎙️ Automático (Áudio se mandar áudio)"
		}

		if newMode != "" {
			settingsMu.Lock()
			settings.VoiceResponseMode = newMode
			settingsMu.Unlock()
			_ = saveSettings()
			addLog("INFO", fmt.Sprintf("Modo de voz alterado para [%s] por %s", newMode, userName))
			sendTelegramMessage(token, userChatID, fmt.Sprintf("✅ <b>Modo de resposta alterado para:</b>\n%s", newLabel), nil)
			return
		}

		currentLabel := "🎙️ Automático (Áudio se mandar áudio)"
		if voiceMode == "always" {
			currentLabel = "🔊 Sempre Áudio"
		} else if voiceMode == "never" {
			currentLabel = "💬 Sempre Texto"
		}

		markup := &InlineKeyboardMarkup{
			InlineKeyboard: [][]InlineKeyboardButton{
				{{Text: "🎙️ Automático (Áudio p/ Áudio)", CallbackData: "voice_mode:auto"}},
				{
					{Text: "🔊 Sempre Áudio", CallbackData: "voice_mode:always"},
					{Text: "💬 Sempre Texto", CallbackData: "voice_mode:never"},
				},
				{
					{Text: "👩 Aoede", CallbackData: "voice_name:aoede"},
					{Text: "👩 Kore", CallbackData: "voice_name:kore"},
					{Text: "👩 Zephyr", CallbackData: "voice_name:zephyr"},
				},
				{
					{Text: "👨 Puck", CallbackData: "voice_name:puck"},
					{Text: "👨 Charon", CallbackData: "voice_name:charon"},
					{Text: "👨 Fenrir", CallbackData: "voice_name:fenrir"},
				},
			},
		}
		msgVoz := fmt.Sprintf("🗣️ <b>Configurações de Voz do %s</b>\n\n• <b>Modo atual:</b> %s\n• <b>Voz atual:</b> <b>%s</b>\n\nToque nos botões abaixo para trocar o modo ou a voz:", botName, currentLabel, currentVoice)
		sendTelegramMessage(token, userChatID, msgVoz, markup)
		return
	}

	if strings.HasPrefix(strings.ToLower(text), "/thor") || strings.EqualFold(text, "relatorio thor") || strings.EqualFold(text, "relatório thor") {
		sendTelegramMessage(token, userChatID, handleThorCommand(text), nil)
		return
	}

	if text == "/status" {
		entities := getHAEntities()
		var turnedOn []string
		for _, e := range entities {
			if (strings.HasPrefix(e.EntityID, "light.") || strings.HasPrefix(e.EntityID, "switch.")) && e.State == "on" {
				if !isEntityAllowed(e.EntityID) {
					continue
				}
				fn := e.EntityID
				if n, ok := e.Attributes["friendly_name"].(string); ok && n != "" {
					fn = n
				}
				turnedOn = append(turnedOn, "- "+fn)
			}
		}

		settingsMu.RLock()
		model := settings.GeminiModel
		lastModel := settings.LastModelUsed
		if lastModel == "" {
			lastModel = model
		}
		sent := settings.MessagesSent
		recv := settings.MessagesReceived
		settingsMu.RUnlock()

		var sb strings.Builder
		if len(turnedOn) > 0 {
			sb.WriteString("💡 <b>Ligados:</b>\n")
			sb.WriteString(strings.Join(turnedOn, "\n"))
			sb.WriteString("\n\n")
		} else {
			sb.WriteString("🌑 <b>Tudo apagado na casa.</b>\n\n")
		}

		sb.WriteString(fmt.Sprintf("🤖 <b>Status do %s</b>\n\n• Sistema: Online\n• Modelo IA: <code>%s</code>\n• Voz TTS: <code>%s</code>\n• Mensagens enviadas: %d\n• Mensagens recebidas: %d\n• Hora: %s",
			botName, lastModel, currentVoice, sent, recv, time.Now().Format("15:04:05")))

		sendTelegramMessage(token, userChatID, sb.String(), nil)
		return
	}

	textLowerClean := strings.ToLower(strings.TrimSpace(text))
	isTunnelQuery := text == "/tunel" || text == "/tunnel" || text == "/p2p" ||
		textLowerClean == "tunel" || textLowerClean == "túnel" || textLowerClean == "tunnel" ||
		textLowerClean == "tunel?" || textLowerClean == "túnel?" || textLowerClean == "tunnel?" ||
		strings.Contains(textLowerClean, "peer id") || strings.Contains(textLowerClean, "peerid") ||
		strings.Contains(textLowerClean, "psk") ||
		strings.Contains(textLowerClean, "falar do tunnel") || strings.Contains(textLowerClean, "falar do tunel") || strings.Contains(textLowerClean, "falar do túnel") ||
		strings.Contains(textLowerClean, "sobre o tunnel") || strings.Contains(textLowerClean, "sobre o tunel") || strings.Contains(textLowerClean, "sobre o túnel") ||
		strings.Contains(textLowerClean, "status do tunnel") || strings.Contains(textLowerClean, "status do tunel") || strings.Contains(textLowerClean, "status do túnel") ||
		strings.Contains(textLowerClean, "link do tunel") || strings.Contains(textLowerClean, "link do túnel") || strings.Contains(textLowerClean, "link do tunnel") ||
		strings.Contains(textLowerClean, "endereco do tunel") || strings.Contains(textLowerClean, "endereço do túnel") || strings.Contains(textLowerClean, "endereco do tunnel") ||
		strings.Contains(textLowerClean, "como está túnel") || strings.Contains(textLowerClean, "como esta túnel") ||
		strings.Contains(textLowerClean, "como está o túnel") || strings.Contains(textLowerClean, "como esta o tunel") || strings.Contains(textLowerClean, "como está o tunnel") ||
		strings.Contains(textLowerClean, "qual https") || strings.Contains(textLowerClean, "qual o https") ||
		strings.Contains(textLowerClean, "url do tunel") || strings.Contains(textLowerClean, "url do tunnel") ||
		strings.Contains(textLowerClean, "p2p tunnel") || strings.Contains(textLowerClean, "p2p tunel")

	if isTunnelQuery {
		tInfo := getTunnelLiveStatus()
		if tInfo != nil && tInfo.Status != "" {
			var sb strings.Builder
			sb.WriteString("🌐 <b>Status do HA P2P Tunnel</b>\n\n")
			sb.WriteString(fmt.Sprintf("• <b>Status:</b> %s\n", tInfo.Status))
			if tInfo.HttpsURL != "" {
				sb.WriteString(fmt.Sprintf("• <b>HTTPS (Acesso Externo):</b>\n<a href=\"%s\">%s</a>\n\n", tInfo.HttpsURL, tInfo.HttpsURL))
			}
			if tInfo.PeerID != "" {
				sb.WriteString(fmt.Sprintf("• <b>Peer ID (Rede Privada):</b>\n<code>%s</code>\n<i>(Toque no código acima para copiar)</i>\n\n", tInfo.PeerID))
			}
			if tInfo.PSK != "" {
				sb.WriteString(fmt.Sprintf("• <b>Senha PSK:</b>\n<code>%s</code>\n", tInfo.PSK))
			} else {
				sb.WriteString("• <b>Senha PSK:</b> <i>Desativada (Acesso livre)</i>\n")
			}

			var markup *InlineKeyboardMarkup
			if tInfo.HttpsURL != "" && strings.HasPrefix(tInfo.HttpsURL, "http") {
				markup = &InlineKeyboardMarkup{
					InlineKeyboard: [][]InlineKeyboardButton{
						{
							{
								Text: "🌐 Abrir Home Assistant (HTTPS)",
								URL:  tInfo.HttpsURL,
							},
						},
					},
				}
			}

			sendTelegramMessage(token, userChatID, sb.String(), markup)
			return
		} else {
			sendTelegramMessage(token, userChatID, "⚠️ O complemento <b>HA P2P Tunnel</b> não está ativo ou não foi detectado no momento.", nil)
			return
		}
	}

	isShoppingLinkQuery := textLowerClean == "/compras" || textLowerClean == "/lista" || textLowerClean == "/smartcart" ||
		textLowerClean == "compras" || textLowerClean == "lista de compras" ||
		isSmartCartLinkRequest(textLowerClean)

	if isShoppingLinkQuery {
		msgSC, markupSC := buildSmartCartLinkTelegramReply()
		sendTelegramMessage(token, userChatID, msgSC, markupSC)
		return
	}

	if !isVoiceInput {
		if spokenQuick, summaryQuick, handled := tryQuickThorShorthand(text, userName); handled {
			addLog("MSG", fmt.Sprintf("[%s]: %s", userName, text))
			fullQuick := spokenQuick + "\n\n" + summaryQuick
			saveConversationRecord(userChatID, userName, "texto", text, fullQuick, "atalho-rapido", 0)
			addLog("IA", fmt.Sprintf("Resposta para [%s]: %s", userName, fullQuick))
			if voiceMode == "always" {
				if audioResp, ttsErr := generateTTSAudio(spokenQuick); ttsErr == nil && len(audioResp) > 0 {
					_ = sendTelegramVoice(token, userChatID, audioResp, "")
					_ = sendTelegramMessage(token, userChatID, formatTelegramHTML(summaryQuick), nil)
					return
				}
			}
			_ = sendTelegramMessage(token, userChatID, formatTelegramHTML(fullQuick), nil)
			return
		}
		if reply, handled := tryControlDevice(text); handled {
			saveConversationRecord(userChatID, userName, "texto", text, stripHTMLTags(reply), "atalho-ha", 0)
			sendTelegramMessage(token, userChatID, reply, nil)
			return
		}
	}

	if enableAI {
		var audioBytes []byte
		if isVoiceInput {
			addLog("VOICE", fmt.Sprintf("Recebida mensagem de voz de [%s]", userName))
			downloaded, err := downloadTelegramFile(token, msg.Voice.FileID)
			if err != nil {
				addLog("WARN", fmt.Sprintf("Falha ao baixar áudio do Telegram: %v", err))
				sendTelegramMessage(token, userChatID, "⚠️ Não consegui baixar o áudio enviado.", nil)
				return
			}
			audioBytes = downloaded
		} else {
			addLog("MSG", fmt.Sprintf("[%s]: %s", userName, text))
		}

		aiRes, err := callGeminiAI(userChatID, userName, text, audioBytes)
		if err != nil {
			addLog("WARN", fmt.Sprintf("Erro IA Gemini: %v", err))
			sendTelegramMessage(token, userChatID, fmt.Sprintf("⚠️ Erro ao consultar IA: %v", err), nil)
			return
		}

		spokenReply := processGeminiActions(aiRes.SpokenText)
		spokenReply, fallbackSummary, fallbackThorChanged := processThorGeminiReplySplit(spokenReply, userName)

		thorSummary := fallbackSummary
		if thorSummary == "" && aiRes.ThorChanged {
			thorSummary = buildThorSummaryBlock()
		}
		if (aiRes.ThorChanged || fallbackThorChanged) && thorSummary == "" {
			thorSummary = buildThorSummaryBlock()
		}

		if actionReply, handled := tryControlDevice(spokenReply); handled {
			spokenReply = actionReply
		}

		fullTextReply := spokenReply
		if thorSummary != "" {
			if fullTextReply != "" {
				fullTextReply = fullTextReply + "\n\n" + thorSummary
			} else {
				fullTextReply = thorSummary
			}
		}

		origem := "texto"
		userMsgRecord := text
		if isVoiceInput {
			origem = "voz"
			if aiRes.Transcript != "" {
				userMsgRecord = aiRes.Transcript
				addLog("VOICE", fmt.Sprintf("[%s (áudio)]: %s", userName, aiRes.Transcript))
			} else {
				userMsgRecord = "(mensagem de voz)"
			}
		}

		saveConversationRecord(userChatID, userName, origem, userMsgRecord, fullTextReply, aiRes.ModelUsed, aiRes.TokensUsed)
		addLog("IA", fmt.Sprintf("Resposta para [%s]: %s", userName, fullTextReply))

		shouldReplyVoice := (voiceMode == "always") || (voiceMode == "auto" && isVoiceInput)
		lowerUserText := strings.ToLower(userMsgRecord + " " + text)
		if strings.Contains(lowerUserText, "responda por audio") || strings.Contains(lowerUserText, "responda por áudio") || strings.Contains(lowerUserText, "responda em audio") || strings.Contains(lowerUserText, "responda em áudio") || strings.Contains(lowerUserText, "manda audio") || strings.Contains(lowerUserText, "manda áudio") || strings.Contains(lowerUserText, "responda aqui") || strings.Contains(lowerUserText, "responde aqui") {
			if isVoiceInput || strings.Contains(lowerUserText, "audio") || strings.Contains(lowerUserText, "áudio") {
				shouldReplyVoice = true
			}
		}
		if aiRes.AudioSpokenByTool && !strings.Contains(lowerUserText, "responda aqui") && !strings.Contains(lowerUserText, "responde aqui") {
			shouldReplyVoice = false
		} else if !aiRes.AudioSpokenByTool {
			if fallbackTarget := detectRequestedAudioTarget(userMsgRecord + " " + text); fallbackTarget != "" && spokenReply != "" && !strings.HasPrefix(strings.TrimSpace(spokenReply), "⚠️") {
				addLog("INFO", fmt.Sprintf("Fallback automático de áudio disparado para %s", fallbackTarget))
				go func(txt, dst string) {
					cleanSpeech := cleanTextForAssistSpeech(txt)
					if n, speakErr := speakTextOnTarget(cleanSpeech, dst); speakErr != nil {
						addLog("WARN", fmt.Sprintf("Erro no fallback automático de áudio (%s): %v", dst, speakErr))
					} else {
						addLog("VOICE", fmt.Sprintf("Resposta falada via Herbie/Fallback (%s | %d bytes MP3)", dst, n))
					}
				}(spokenReply, fallbackTarget)
				shouldReplyVoice = false
			}
		}

		if shouldReplyVoice && spokenReply != "" && !strings.HasPrefix(strings.TrimSpace(spokenReply), "⚠️") {
			audioResp, err := generateTTSAudio(spokenReply)
			if err == nil && len(audioResp) > 0 {
				err = sendTelegramVoice(token, userChatID, audioResp, "")
				if err == nil {
					if thorSummary != "" {
						_ = sendTelegramMessage(token, userChatID, formatTelegramHTML(thorSummary), nil)
					}
					if isSmartCartLinkRequest(lowerUserText) {
						msgSC, markupSC := buildSmartCartLinkTelegramReply()
						_ = sendTelegramMessage(token, userChatID, msgSC, markupSC)
					}
					return
				}
				addLog("WARN", fmt.Sprintf("Falha ao enviar voz no Telegram: %v. Enviando texto.", err))
			}
		}

		var replyMarkup *InlineKeyboardMarkup
		if isSmartCartLinkRequest(lowerUserText) {
			if pubURL := getSmartCartPublicURL(); pubURL != "" {
				replyMarkup = &InlineKeyboardMarkup{
					InlineKeyboard: [][]InlineKeyboardButton{
						{{Text: "🛒 Abrir SmartCart (HTTPS)", URL: pubURL}},
					},
				}
			}
		}
		formattedReply := formatTelegramHTML(fullTextReply)
		_ = sendTelegramMessage(token, userChatID, formattedReply, replyMarkup)
	} else {
		sendTelegramMessage(token, userChatID, "🤖 A IA está desativada no momento.", nil)
	}
}

// ==========================================
// REST Send Notification
// ==========================================

type SendNotificationRequest struct {
	Message string `json:"message"`
	Target  string `json:"target"`
}

func sendNotificationToTargets(target, message string) ([]string, error) {
	settingsMu.RLock()
	token := settings.TelegramBotToken
	adminChatID := settings.AdminChatID
	users := settings.TelegramUsers
	settingsMu.RUnlock()

	if token == "" {
		return nil, fmt.Errorf("token do Telegram não configurado")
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

	formattedMsg := formatTelegramHTML(message)
	var sent []string
	for _, cid := range targets {
		err := sendTelegramMessage(token, cid, formattedMsg, nil)
		if err == nil {
			sent = append(sent, cid)
		}
	}

	addLog("INFO", fmt.Sprintf("Notificação enviada para %v: %s", sent, message))
	return sent, nil
}

func handleSendTelegram(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, `{"error":"Method not allowed"}`, http.StatusMethodNotAllowed)
		return
	}

	var req SendNotificationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, `{"error":"Invalid JSON payload"}`, http.StatusBadRequest)
		return
	}

	if tryHandleBandTunnel(w, req.Target, req.Message) {
		return
	}

	if strings.TrimSpace(req.Message) == "" {
		http.Error(w, `{"error":"Message is empty"}`, http.StatusBadRequest)
		return
	}

	sent, err := sendNotificationToTargets(req.Target, req.Message)
	if err != nil {
		http.Error(w, fmt.Sprintf(`{"error":"%s"}`, err.Error()), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"sent_to": sent,
		"count":   len(sent),
	})
}

func handleGetStatus(w http.ResponseWriter, r *http.Request) {
	settingsMu.RLock()
	defer settingsMu.RUnlock()

	activeCount := 0
	pendingCount := 0
	for _, u := range settings.TelegramUsers {
		if u.Status == "admin" || u.Status == "allowed" {
			activeCount++
		} else if u.Status == "pending" {
			pendingCount++
		}
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"status":              "Online",
		"version":             AppVersion,
		"bot_name":            settings.BotName,
		"bot_username":        settings.BotUsername,
		"has_token":           settings.TelegramBotToken != "",
		"has_gemini":          settings.GeminiAPIKey != "",
		"gemini_model":        settings.GeminiModel,
		"models_priority":     settings.ModelsPriority,
		"last_model_used":     settings.LastModelUsed,
		"voice_response_mode": settings.VoiceResponseMode,
		"voice_name":          settings.VoiceName,
		"pet_name":            settings.PetName,
		"pet_food_goal":       settings.PetFoodGoal,
		"pet_water_goal":      settings.PetWaterGoal,
		"pet_day_cutoff_hour": settings.PetDayCutoffHour,
		"pet_logical_day":     thorLogicalToday(),
		"admin_chat_id":       settings.AdminChatID,
		"active_users":        activeCount,
		"pending_users":       pendingCount,
		"messages_sent":       settings.MessagesSent,
		"messages_received":   settings.MessagesReceived,
		"tokens_used":         settings.AITokensUsed,
	})
}

func handleTestNotification(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, `{"error":"Method not allowed"}`, http.StatusMethodNotAllowed)
		return
	}

	settingsMu.RLock()
	token := settings.TelegramBotToken
	adminID := settings.AdminChatID
	botName := settings.BotName
	settingsMu.RUnlock()

	if token == "" || adminID == "" {
		http.Error(w, `{"error":"Token do Telegram ou Chat ID do Administrador não configurados"}`, http.StatusBadRequest)
		return
	}

	testMsg := fmt.Sprintf("🔔 <b>Teste de Notificação Bem-Sucedido!</b>\n\nO assistente <b>%s</b> está conectado e operando normalmente!\n🕒 Hora: %s", botName, time.Now().Format("15:04:05"))
	err := sendTelegramMessage(token, adminID, testMsg, nil)
	if err != nil {
		http.Error(w, fmt.Sprintf(`{"error":"Falha ao enviar mensagem: %v"}`, err), http.StatusInternalServerError)
		return
	}

	callSupervisorService("persistent_notification", "create", map[string]interface{}{
		"title":           "🔔 Teste IABoT Concluído",
		"message":         "Notificação de teste enviada com sucesso ao Telegram do Administrador!",
		"notification_id": "iabot_test_success",
	})

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"message": "Notificação enviada com sucesso!",
	})
}

func handleSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		settingsMu.RLock()
		resp := map[string]interface{}{
			"bot_name":            settings.BotName,
			"bot_username":        settings.BotUsername,
			"admin_chat_id":       settings.AdminChatID,
			"enable_ai":           settings.EnableAI,
			"gemini_model":        settings.GeminiModel,
			"models_priority":     settings.ModelsPriority,
			"last_model_used":     settings.LastModelUsed,
			"voice_response_mode": settings.VoiceResponseMode,
			"voice_name":          settings.VoiceName,
			"pet_name":            settings.PetName,
			"pet_food_goal":       settings.PetFoodGoal,
			"pet_water_goal":      settings.PetWaterGoal,
			"pet_day_cutoff_hour": settings.PetDayCutoffHour,
			"pet_logical_day":     thorLogicalToday(),
			"system_prompt":       settings.SystemPrompt,
			"telegram_bot_token":  settings.TelegramBotToken,
			"gemini_api_key":      settings.GeminiAPIKey,
			"has_token":           settings.TelegramBotToken != "",
			"has_gemini":          settings.GeminiAPIKey != "",
		}
		settingsMu.RUnlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
		return
	}

	if r.Method == http.MethodPost {
		var payload struct {
			TelegramBotToken  string `json:"telegram_bot_token"`
			AdminChatID       string `json:"admin_chat_id"`
			BotName           string `json:"bot_name"`
			EnableAI          bool   `json:"enable_ai"`
			GeminiAPIKey      string `json:"gemini_api_key"`
			GeminiModel       string `json:"gemini_model"`
			ModelsPriority    string `json:"models_priority"`
			VoiceResponseMode string  `json:"voice_response_mode"`
			VoiceName         string  `json:"voice_name"`
			PetName           string  `json:"pet_name"`
			PetFoodGoal       float64 `json:"pet_food_goal"`
			PetWaterGoal      float64 `json:"pet_water_goal"`
			PetDayCutoffHour  int     `json:"pet_day_cutoff_hour"`
			SystemPrompt      string  `json:"system_prompt"`
		}

		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			http.Error(w, `{"error":"Invalid JSON"}`, http.StatusBadRequest)
			return
		}

		settingsMu.Lock()
		if payload.TelegramBotToken != "" {
			settings.TelegramBotToken = strings.TrimSpace(payload.TelegramBotToken)
		}
		if payload.GeminiAPIKey != "" {
			settings.GeminiAPIKey = strings.TrimSpace(payload.GeminiAPIKey)
		}
		if payload.AdminChatID != "" {
			settings.AdminChatID = strings.TrimSpace(payload.AdminChatID)
		}
		if payload.BotName != "" {
			settings.BotName = strings.TrimSpace(payload.BotName)
		}
		if payload.GeminiModel != "" {
			settings.GeminiModel = strings.TrimSpace(payload.GeminiModel)
		}
		if payload.ModelsPriority != "" {
			settings.ModelsPriority = strings.TrimSpace(payload.ModelsPriority)
		}
		if payload.VoiceResponseMode != "" {
			settings.VoiceResponseMode = strings.TrimSpace(payload.VoiceResponseMode)
		}
		if payload.VoiceName != "" {
			settings.VoiceName = strings.TrimSpace(payload.VoiceName)
		}
		if payload.PetName != "" {
			settings.PetName = strings.TrimSpace(payload.PetName)
		}
		if payload.PetFoodGoal > 0 {
			settings.PetFoodGoal = payload.PetFoodGoal
		}
		if payload.PetWaterGoal > 0 {
			settings.PetWaterGoal = payload.PetWaterGoal
		}
		if payload.PetDayCutoffHour >= 1 && payload.PetDayCutoffHour <= 11 {
			settings.PetDayCutoffHour = payload.PetDayCutoffHour
		}
		if payload.SystemPrompt != "" {
			settings.SystemPrompt = strings.TrimSpace(payload.SystemPrompt)
		}
		settings.ModelsPriority, settings.GeminiModel = sanitizeModels(settings.ModelsPriority, settings.GeminiModel)
		settings.EnableAI = payload.EnableAI
		settingsMu.Unlock()

		_ = saveSettings()
		updateSupervisorSensor()
		updateThorSensors()
		addLog("INFO", "Configurações do IABoT atualizadas com sucesso")

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"success": true})
		return
	}
}

func handleHAEntities(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		entities := getHAEntities()
		settingsMu.RLock()
		useFilter := settings.UseEntityFilter
		allowedList := settings.AllowedEntities
		settingsMu.RUnlock()

		allowedMap := make(map[string]bool)
		for _, id := range allowedList {
			allowedMap[strings.ToLower(strings.TrimSpace(id))] = true
		}

		type EntityItem struct {
			EntityID     string `json:"entity_id"`
			FriendlyName string `json:"friendly_name"`
			Domain       string `json:"domain"`
			State        string `json:"state"`
			Allowed      bool   `json:"allowed"`
		}

		var result []EntityItem
		for _, e := range entities {
			parts := strings.Split(e.EntityID, ".")
			domain := parts[0]
			if domain != "light" && domain != "switch" && domain != "fan" {
				continue
			}
			fn := e.EntityID
			if n, ok := e.Attributes["friendly_name"].(string); ok && n != "" {
				fn = n
			}
			isAllowed := isEntityAllowed(e.EntityID)
			if useFilter {
				isAllowed = allowedMap[strings.ToLower(e.EntityID)]
			}
			result = append(result, EntityItem{
				EntityID:     e.EntityID,
				FriendlyName: fn,
				Domain:       domain,
				State:        e.State,
				Allowed:      isAllowed,
			})
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"use_entity_filter": useFilter,
			"entities":          result,
		})
		return
	}

	if r.Method == http.MethodPost {
		var req struct {
			UseEntityFilter bool     `json:"use_entity_filter"`
			AllowedEntities []string `json:"allowed_entities"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, `{"error":"Invalid JSON"}`, http.StatusBadRequest)
			return
		}

		settingsMu.Lock()
		settings.UseEntityFilter = req.UseEntityFilter
		settings.AllowedEntities = req.AllowedEntities
		settingsMu.Unlock()

		_ = saveSettings()
		addLog("INFO", fmt.Sprintf("Filtro de entidades atualizado (%d permitidas, filtro ativo: %v)", len(req.AllowedEntities), req.UseEntityFilter))

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"success": true})
		return
	}
}

func handleUsers(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		settingsMu.RLock()
		userList := make([]*TelegramUser, 0, len(settings.TelegramUsers))
		for _, u := range settings.TelegramUsers {
			userList = append(userList, u)
		}
		settingsMu.RUnlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(userList)
		return
	}

	if r.Method == http.MethodPost {
		var req struct {
			Action string `json:"action"`
			ChatID string `json:"chat_id"`
			Name   string `json:"name"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, `{"error":"Invalid JSON"}`, http.StatusBadRequest)
			return
		}

		settingsMu.Lock()
		u, exists := settings.TelegramUsers[req.ChatID]
		if !exists && req.Action != "delete" {
			settingsMu.Unlock()
			http.Error(w, `{"error":"Usuário não encontrado"}`, http.StatusNotFound)
			return
		}

		token := settings.TelegramBotToken

		switch req.Action {
		case "approve":
			u.Status = "allowed"
			if req.Name != "" {
				u.Name = req.Name
			}
			go sendTelegramMessage(token, req.ChatID, "🎉 <b>Seu acesso foi autorizado pelo Administrador!</b>", nil)
		case "block":
			u.Status = "blocked"
		case "set_admin":
			u.Status = "admin"
			settings.AdminChatID = req.ChatID
		case "rename":
			if req.Name != "" {
				u.Name = req.Name
			}
		case "delete":
			delete(settings.TelegramUsers, req.ChatID)
		}
		settingsMu.Unlock()

		_ = saveSettings()
		updateSupervisorSensor()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"success": true})
		return
	}
}

func handleLogs(w http.ResponseWriter, r *http.Request) {
	logsMu.RLock()
	defer logsMu.RUnlock()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(recentLogs)
}

// ==========================================
// Ingress Dashboard Web (via go:embed)
// ==========================================

func handleDashboard(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" && r.URL.Path != "/index.html" {
		http.NotFound(w, r)
		return
	}

	rendered := strings.ReplaceAll(dashboardHTML, "{{APP_VERSION}}", AppVersion)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(rendered))
}

func main() {
	loadSettings()
	initThorDB()
	initHistoryDB()
	loadAntigravityState()
	addLog("INFO", fmt.Sprintf("Iniciando IABoT v%s...", AppVersion))
	settingsMu.RLock()
	curToken := settings.TelegramBotToken
	settingsMu.RUnlock()
	if curToken != "" {
		go fetchBotInfo(curToken)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go startTelegramPolling(ctx)

	go func() {
		updateAntigravitySensor()
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(30 * time.Second):
				updateSupervisorSensor()
				updateThorSensors()
				updateAntigravitySensor()
			}
		}
	}()

	mux := http.NewServeMux()
	mux.HandleFunc("/", handleDashboard)
	mux.HandleFunc("/api/send_telegram", handleSendTelegram)
	mux.HandleFunc("/api/telegram/send", handleSendTelegram)
	mux.HandleFunc("/send", handleSendTelegram)
	mux.HandleFunc("/api/status", handleGetStatus)
	mux.HandleFunc("/api/test_notification", handleTestNotification)
	mux.HandleFunc("/api/settings", handleSettings)
	mux.HandleFunc("/api/ha_entities", handleHAEntities)
	mux.HandleFunc("/api/users", handleUsers)
	mux.HandleFunc("/api/logs", handleLogs)
	mux.HandleFunc("/api/conversations", handleConversationsAPI)
	mux.HandleFunc("/api/thor/log", handleThorLogAPI)
	mux.HandleFunc("/api/thor/undo", handleThorUndoAPI)
	mux.HandleFunc("/api/thor/summary", handleThorSummaryAPI)
	mux.HandleFunc("/api/mdz16/radios", handleMDZ16Radios)
	mux.HandleFunc("/api/mdz16/radio", handleMDZ16RadioStream)
	mux.HandleFunc("/api/mdz16/radio.mp3", handleMDZ16RadioStream)
	mux.HandleFunc("/api/mdz16/play_radio", handleMDZ16PlayRadio)
	mux.HandleFunc("/api/mdz16/stop", handleMDZ16Stop)
	mux.HandleFunc("/api/mdz16/volume", handleMDZ16Volume)
	mux.HandleFunc("/api/mdz16/tts.wav", handleMDZ16TTSWav)
	mux.HandleFunc("/api/mdz16/tts.mp3", handleMDZ16TTSMp3)
	mux.HandleFunc("/api/mdz16/ask", handleMDZ16Ask)
	mux.HandleFunc("/api/assist", handleAssist)
	mux.HandleFunc("/api/ask", handleAsk)
	mux.HandleFunc("/api/band/logs", handleBandLogs)
	mux.HandleFunc("/api/antigravity/event", handleAntigravityEvent)
	mux.HandleFunc("/api/antigravity/status", handleAntigravityStatus)

	port := os.Getenv("PORT")
	if port == "" {
		port = DefaultPort
	}

	server := &http.Server{
		Addr:    ":" + port,
		Handler: mux,
	}

	go func() {
		addLog("INFO", fmt.Sprintf("Servidor HTTP rodando na porta %s", port))
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			addLog("WARN", fmt.Sprintf("Erro no servidor HTTP: %v", err))
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	<-sigCh

	addLog("INFO", "Encerrando IABoT...")
	cancel()
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()
	_ = server.Shutdown(shutdownCtx)
}
