package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const (
	haLocalBaseURL         = "http://192.168.100.10:8099"
	mdz16MediaPlayerEntity = "media_player.caixa_xiaomi"
)

var (
	mdz16Mu             sync.Mutex
	mdz16RadioURL       string
	mdz16PlayerURLs     = make(map[string]string)
	mdz16RadioCancels   = make(map[string]context.CancelFunc)
	mdz16RadioStreamIDs = make(map[string]uint64)
	mdz16TTSWav         []byte
	mdz16TTSMp3         []byte
	mdz16LastAction     time.Time
	mdz16ExplicitVolAt  = make(map[string]time.Time)
	mdz16PlayerTTSSeq   = make(map[string]uint64)
	mdz16LastTVApp      = make(map[string]string)
	mdz16LastTVAppAt    = make(map[string]time.Time)
)

var audioTargetOptions = []string{
	"Caixa Xiaomi",
	"Banheiro (Nest)",
	"TV do Quarto",
	"TV da Sala",
	"Caixa + Banheiro",
	"Todas",
	"Alexa (Echo Dot)",
	"Todas + Alexa",
}

var knownAudioPlayers = []string{
	"media_player.caixa_xiaomi",
	"media_player.google_nest",
	"media_player.smart_tv",
	"media_player.tv_sala_3",
}

func cancelRadioStreamLocked(playerKey string) {
	if cancel, ok := mdz16RadioCancels[playerKey]; ok && cancel != nil {
		cancel()
	}
	delete(mdz16RadioCancels, playerKey)
}

func cancelAllRadioStreamsLocked() {
	for k, cancel := range mdz16RadioCancels {
		if cancel != nil {
			cancel()
		}
		delete(mdz16RadioCancels, k)
	}
}

func resolveAudioTargets(destino string) (players []string, includeAlexa bool) {
	if strings.Contains(destino, ",") {
		seen := make(map[string]bool)
		for _, part := range strings.Split(destino, ",") {
			token := strings.TrimSpace(part)
			if token == "" {
				continue
			}
			subPlayers, subAlexa := resolveAudioTargets(token)
			if subAlexa {
				includeAlexa = true
			}
			for _, p := range subPlayers {
				if !seen[p] {
					seen[p] = true
					players = append(players, p)
				}
			}
		}
		if len(players) == 0 && !includeAlexa {
			return []string{"media_player.caixa_xiaomi"}, false
		}
		return players, includeAlexa
	}

	low := strings.ToLower(strings.TrimSpace(destino))
	switch low {
	case "", "caixa xiaomi", "caixa", "xiaomi", "mdz16", "sala":
		return []string{"media_player.caixa_xiaomi"}, false
	case "banheiro (nest)", "banheiro", "nest", "google nest", "google_nest":
		return []string{"media_player.google_nest"}, false
	case "tv do quarto", "tv quarto", "quarto", "smart_tv", "tv aiwa", "aiwa", "tv quarto aiwa", "televisão do quarto", "televisao do quarto":
		return []string{"media_player.smart_tv"}, false
	case "tv da sala", "tv sala", "televisão da sala", "televisao da sala":
		return []string{"media_player.tv_sala_3"}, false
	case "caixa + banheiro", "sala + banheiro", "sala e banheiro", "junto", "sincronizado":
		return []string{"media_player.caixa_xiaomi", "media_player.google_nest"}, false
	case "todas", "tudo", "casa", "todas (caixa + nest + tv quarto)":
		return []string{"media_player.caixa_xiaomi", "media_player.google_nest", "media_player.smart_tv"}, false
	case "alexa (echo dot)", "alexa", "echo", "echo dot", "echos":
		return nil, true
	case "todas + alexa", "todas + alexa (avisos)":
		return []string{"media_player.caixa_xiaomi", "media_player.google_nest"}, true
	default:
		if strings.HasPrefix(low, "media_player.") {
			return []string{strings.TrimSpace(destino)}, false
		}
		return []string{"media_player.caixa_xiaomi"}, false
	}
}

func discoverAlexaPlayers() []string {
	states := getHAEntities()
	var found []string
	for _, st := range states {
		if !strings.HasPrefix(st.EntityID, "media_player.") {
			continue
		}
		if strings.EqualFold(st.State, "unavailable") {
			continue
		}
		low := strings.ToLower(st.EntityID)
		_, hasLastCalled := st.Attributes["last_called"]
		_, hasBT := st.Attributes["bluetooth_list"]
		if hasLastCalled || hasBT || strings.Contains(low, "echo") || strings.Contains(low, "alexa") {
			found = append(found, st.EntityID)
		}
	}
	return found
}

type MDZ16RadioFavorite struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

var mdz16Favorites = []MDZ16RadioFavorite{
	{Name: "CC247", URL: "https://26283.live.streamtheworld.com/CC247AAC.aac"},
	{Name: "K-LOVE", URL: "https://maestro.emfcdn.com/stream_for/k-love/airable/aac"},
	{Name: "K-LOVE Pop", URL: "https://maestro.emfcdn.com/stream_for/k-love-pop/airable/aac"},
	{Name: "K-LOVE 2000s", URL: "https://maestro.emfcdn.com/stream_for/k-love-2000s/airable/aac"},
	{Name: "K-LOVE 90s", URL: "https://maestro.emfcdn.com/stream_for/k-love-90s/airable/aac"},
	{Name: "K-LOVE 80s", URL: "https://maestro.emfcdn.com/stream_for/k-love-80s/airable/aac"},
	{Name: "Air1", URL: "https://maestro.emfcdn.com/stream_for/air1/airable/aac"},
	{Name: "ChristianRock.net", URL: "https://listen.christianrock.net/stream/11/"},
	{Name: "Rede Mensagem", URL: "https://stm27.xcast.com.br:10730/stream"},
	{Name: "Novo Tempo", URL: "https://streamradio.novotempo.com/CDN-RADIO-PT/smil:radionovotempo.smil/playlist.m3u8"},
	{Name: "Antena 1 POA", URL: "https://antenaone.crossradio.com.br/stream/1"},
	{Name: "Continental POA", URL: "https://cast3.my-control-panel.com/proxy/rede/mp3"},
	{Name: "Atlântida POA", URL: "https://1852747t.ha.azioncdn.net/primary/atl_poa.sdp/playlist.m3u8"},
	{Name: "The Breeze (EUA)", URL: "http://listen.181fm.com/181-breeze_128k.mp3"},
}

func findMDZ16Favorite(name string) (string, bool) {
	needle := strings.ToLower(strings.TrimSpace(name))
	if needle == "" {
		return "", false
	}
	for _, f := range mdz16Favorites {
		if strings.ToLower(f.Name) == needle {
			return f.URL, true
		}
	}
	return "", false
}

func mdz16FavoriteNames() []string {
	names := make([]string, len(mdz16Favorites))
	for i, f := range mdz16Favorites {
		names[i] = f.Name
	}
	return names
}

func convertAudioToMDZ16Mp3(audioBytes []byte) ([]byte, error) {
	if len(audioBytes) == 0 {
		return nil, fmt.Errorf("áudio vazio")
	}
	cmd := exec.Command(
		"ffmpeg", "-y", "-hide_banner", "-loglevel", "error",
		"-i", "pipe:0",
		"-af", "adelay=400|400,apad=pad_dur=0.4,aresample=44100",
		"-ac", "2",
		"-acodec", "libmp3lame",
		"-b:a", "128k",
		"-f", "mp3",
		"pipe:1",
	)
	cmd.Stdin = bytes.NewReader(audioBytes)
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("ffmpeg mp3: %v (%s)", err, strings.TrimSpace(errBuf.String()))
	}
	if out.Len() == 0 {
		return nil, fmt.Errorf("ffmpeg gerou mp3 vazio")
	}
	return out.Bytes(), nil
}

func convertAudioToMDZ16Wav(audioBytes []byte) ([]byte, error) {
	if len(audioBytes) == 0 {
		return nil, fmt.Errorf("áudio vazio")
	}
	cmd := exec.Command(
		"ffmpeg", "-y", "-hide_banner", "-loglevel", "error",
		"-i", "pipe:0",
		"-af", "adelay=250|250,aresample=24000",
		"-ac", "1",
		"-acodec", "pcm_s16le",
		"-f", "wav",
		"pipe:1",
	)
	cmd.Stdin = bytes.NewReader(audioBytes)
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("ffmpeg wav: %v (%s)", err, strings.TrimSpace(errBuf.String()))
	}
	if out.Len() == 0 {
		return nil, fmt.Errorf("ffmpeg gerou wav vazio")
	}
	return out.Bytes(), nil
}

func convertWavToOgg(wavBytes []byte) ([]byte, error) {
	if len(wavBytes) == 0 {
		return nil, fmt.Errorf("wav vazio")
	}
	cmd := exec.Command(
		"ffmpeg", "-y", "-hide_banner", "-loglevel", "error",
		"-i", "pipe:0",
		"-c:a", "libopus",
		"-b:a", "32k",
		"-f", "ogg",
		"pipe:1",
	)
	cmd.Stdin = bytes.NewReader(wavBytes)
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("ffmpeg ogg: %v (%s)", err, strings.TrimSpace(errBuf.String()))
	}
	if out.Len() == 0 {
		return nil, fmt.Errorf("ffmpeg gerou ogg vazio")
	}
	return out.Bytes(), nil
}

func getHAEntityStateByID(entityID string) (HAEntityState, bool) {
	for _, st := range getHAEntities() {
		if st.EntityID == entityID {
			return st, true
		}
	}
	return HAEntityState{}, false
}

func isIgnoredTVActivity(act string) bool {
	low := strings.ToLower(strings.TrimSpace(act))
	return low == "" ||
		low == "com.google.android.apps.mediashell" ||
		low == "com.google.android.tv.remote.service" ||
		low == "com.android.systemui"
}

func snapshotTVActivity(player string) (wasOn bool, prevApp string) {
	if player != "media_player.smart_tv" {
		return false, ""
	}
	states := getHAEntities()
	stateMap := make(map[string]HAEntityState, len(states))
	for _, st := range states {
		stateMap[st.EntityID] = st
	}
	rem, hasRem := stateMap["remote.tv_do_quarto"]
	mp, hasMP := stateMap["media_player.tv_do_quarto"]
	wasOn = (hasRem && strings.EqualFold(rem.State, "on")) || (hasMP && strings.EqualFold(mp.State, "on"))

	act := ""
	if hasRem {
		if v, ok := rem.Attributes["current_activity"].(string); ok {
			act = strings.TrimSpace(v)
		}
	}
	if act == "" && hasMP {
		if v, ok := mp.Attributes["app_id"].(string); ok {
			act = strings.TrimSpace(v)
		}
	}

	mdz16Mu.Lock()
	defer mdz16Mu.Unlock()
	if !isIgnoredTVActivity(act) {
		mdz16LastTVApp[player] = act
		mdz16LastTVAppAt[player] = time.Now()
		return wasOn, act
	}
	if cached := mdz16LastTVApp[player]; cached != "" && time.Since(mdz16LastTVAppAt[player]) < 2*time.Minute {
		return wasOn, cached
	}
	return wasOn, ""
}

func restoreTVAfterTTS(player string, mySeq uint64, mp3BytesLen int, tvWasOn bool, prevApp string) {
	if player != "media_player.smart_tv" {
		return
	}
	estSec := float64(mp3BytesLen) / 16000.0
	if estSec < 2.0 {
		estSec = 2.0
	}
	time.Sleep(2 * time.Second)

	deadline := time.Duration((estSec + 12.0) * float64(time.Second))
	maxWait := time.Duration((estSec + 4.0) * float64(time.Second))
	start := time.Now()
	sawPlaying := false

	for time.Since(start) < deadline {
		mdz16Mu.Lock()
		curSeq := mdz16PlayerTTSSeq[player]
		mdz16Mu.Unlock()
		if curSeq != mySeq {
			return
		}
		if st, ok := getHAEntityStateByID(player); ok {
			low := strings.ToLower(strings.TrimSpace(st.State))
			if low == "playing" || low == "buffering" {
				sawPlaying = true
			} else if sawPlaying && (low == "idle" || low == "paused" || low == "off") {
				break
			}
		}
		if time.Since(start) >= maxWait {
			break
		}
		time.Sleep(700 * time.Millisecond)
	}

	mdz16Mu.Lock()
	curSeq := mdz16PlayerTTSSeq[player]
	mdz16Mu.Unlock()
	if curSeq != mySeq {
		return
	}

	_ = callHAService("media_player", "turn_off", map[string]interface{}{"entity_id": player})
	time.Sleep(900 * time.Millisecond)

	mdz16Mu.Lock()
	curSeq = mdz16PlayerTTSSeq[player]
	mdz16Mu.Unlock()
	if curSeq != mySeq {
		return
	}

	if tvWasOn {
		rem, hasRem := getHAEntityStateByID("remote.tv_do_quarto")
		curAct := ""
		if hasRem {
			if v, ok := rem.Attributes["current_activity"].(string); ok {
				curAct = strings.TrimSpace(v)
			}
		}
		if prevApp != "" && !strings.EqualFold(curAct, prevApp) {
			_ = callHAService("remote", "turn_on", map[string]interface{}{
				"entity_id": "remote.tv_do_quarto",
				"activity":  prevApp,
			})
		} else if strings.EqualFold(curAct, "com.google.android.apps.mediashell") {
			_ = callHAService("remote", "send_command", map[string]interface{}{
				"entity_id": "remote.tv_do_quarto",
				"command":   "BACK",
			})
		}
	}
	addLog("INFO", fmt.Sprintf("TV do Quarto restaurada após resposta do Herbie (app=%s)", prevApp))
}

func ensureMinSpeechVolume(player string) (needsPostCheck bool) {
	if player != "media_player.caixa_xiaomi" && player != "media_player.google_nest" {
		return false
	}
	mdz16Mu.Lock()
	explicitAt := mdz16ExplicitVolAt[player]
	mdz16Mu.Unlock()
	if !explicitAt.IsZero() && time.Since(explicitAt) < 15*time.Second {
		return false
	}

	st, ok := getHAEntityStateByID(player)
	if !ok {
		return true
	}
	curLvl, hasVol := st.Attributes["volume_level"].(float64)
	if !hasVol {
		return true
	}
	if curLvl < 0.50 {
		if err := callHAService("media_player", "volume_set", map[string]interface{}{
			"entity_id":    player,
			"volume_level": 0.50,
		}); err == nil {
			addLog("INFO", fmt.Sprintf("Volume mínimo de fala (50%%) aplicado em %s (estava %.0f%%)", player, curLvl*100.0))
		}
	}
	return false
}

func detectRequestedAudioTarget(userText string) string {
	low := strings.ToLower(strings.TrimSpace(userText))
	if low == "" {
		return ""
	}
	for _, herePhrase := range []string{"responda aqui", "responde aqui", "no telegram", "pelo telegram", "aqui mesmo"} {
		if strings.Contains(low, herePhrase) {
			return ""
		}
	}

	hasSpeechCue := false
	for _, cue := range []string{"fala", "fale", "falando", "responde", "responda", "responder", "manda", "mande", "mandar", "avisa", "avise", "diga", "diz", "repete", "repita", "de novo", "novamente"} {
		if strings.Contains(low, cue) {
			hasSpeechCue = true
			break
		}
	}
	if !hasSpeechCue {
		return ""
	}

	targetMap := []struct {
		phrase string
		target string
	}{
		{"tv do quarto", "TV do Quarto"},
		{"tv quarto", "TV do Quarto"},
		{"tv aiwa", "TV do Quarto"},
		{"aiwa", "TV do Quarto"},
		{"televisão do quarto", "TV do Quarto"},
		{"televisao do quarto", "TV do Quarto"},
		{"tv da sala", "TV da Sala"},
		{"tv sala", "TV da Sala"},
		{"televisão da sala", "TV da Sala"},
		{"televisao da sala", "TV da Sala"},
		{"nest", "Banheiro (Nest)"},
		{"banheiro", "Banheiro (Nest)"},
		{"caixa xiaomi", "Caixa Xiaomi"},
		{"caixinha", "Caixa Xiaomi"},
		{"na caixa", "Caixa Xiaomi"},
		{"pela caixa", "Caixa Xiaomi"},
		{"mdz16", "Caixa Xiaomi"},
		{"alexa", "Alexa (Echo Dot)"},
		{"echo dot", "Alexa (Echo Dot)"},
		{"na echo", "Alexa (Echo Dot)"},
	}
	for _, item := range targetMap {
		if strings.Contains(low, item.phrase) {
			return item.target
		}
	}
	return ""
}

func preparePlayerForNewMedia(player string) {
	mdz16Mu.Lock()
	mdz16PlayerTTSSeq[player]++
	hadStream := mdz16RadioCancels[player] != nil
	if hadStream {
		cancelRadioStreamLocked(player)
	}
	mdz16Mu.Unlock()

	stopErr := callHAService("media_player", "media_stop", map[string]interface{}{"entity_id": player})
	if hadStream || stopErr == nil {
		time.Sleep(800 * time.Millisecond)
	}
}

func speakTextOnMDZ16(text string) (int, error) {
	return speakTextOnTarget(text, "")
}

func speakTextOnTarget(text, destino string) (int, error) {
	clean := strings.TrimSpace(reTranscricao.ReplaceAllString(text, ""))
	if clean == "" {
		return 0, fmt.Errorf("texto vazio para falar na saída de áudio")
	}

	players, includeAlexa := resolveAudioTargets(destino)
	var mp3Bytes []byte

	mdz16Mu.Lock()
	mdz16LastAction = time.Now()
	mdz16Mu.Unlock()

	if len(players) > 0 {
		rawAudio, err := generateTTSAudio(clean)
		if err != nil {
			return 0, fmt.Errorf("erro TTS: %w", err)
		}

		mp3Bytes, err = convertAudioToMDZ16Mp3(rawAudio)
		if err != nil {
			return 0, err
		}

		mdz16Mu.Lock()
		mdz16TTSMp3 = mp3Bytes
		mdz16LastAction = time.Now()
		mdz16Mu.Unlock()

		var wg sync.WaitGroup
		var errMu sync.Mutex
		var errs []string
		successCount := 0
		ts := time.Now().UnixMilli()

		for _, p := range players {
			wg.Add(1)
			go func(player string) {
				defer wg.Done()
				var tvWasOn bool
				var prevApp string
				if player == "media_player.smart_tv" {
					tvWasOn, prevApp = snapshotTVActivity(player)
				}
				preparePlayerForNewMedia(player)
				mdz16Mu.Lock()
				mySeq := mdz16PlayerTTSSeq[player]
				mdz16Mu.Unlock()

				needsPostVol := ensureMinSpeechVolume(player)
				ttsURL := fmt.Sprintf("%s/api/mdz16/tts.mp3?player=%s&t=%d", haLocalBaseURL, url.QueryEscape(player), ts)
				err := callHAService("media_player", "play_media", map[string]interface{}{
					"entity_id":          player,
					"media_content_id":   ttsURL,
					"media_content_type": "music",
					"extra": map[string]interface{}{
						"title": "Herbie",
					},
				})
				errMu.Lock()
				if err != nil {
					errs = append(errs, fmt.Sprintf("%s: %v", player, err))
				} else {
					successCount++
				}
				errMu.Unlock()

				if err == nil {
					if needsPostVol {
						go func(pl string, seq uint64) {
							time.Sleep(1200 * time.Millisecond)
							mdz16Mu.Lock()
							same := mdz16PlayerTTSSeq[pl] == seq
							mdz16Mu.Unlock()
							if same {
								_ = ensureMinSpeechVolume(pl)
							}
						}(player, mySeq)
					}
					if player == "media_player.smart_tv" {
						go restoreTVAfterTTS(player, mySeq, len(mp3Bytes), tvWasOn, prevApp)
					}
				}
			}(p)
		}
		wg.Wait()

		if len(errs) > 0 {
			addLog("WARN", fmt.Sprintf("TTS parcial no Centro de Áudio (%d/%d ok): %s", successCount, len(players), strings.Join(errs, "; ")))
		}
		if successCount == 0 && !includeAlexa {
			return len(mp3Bytes), fmt.Errorf("falha ao tocar TTS em %s: %s", strings.Join(players, ", "), strings.Join(errs, "; "))
		}
	}

	if includeAlexa {
		alexaTargets := discoverAlexaPlayers()
		if len(alexaTargets) == 0 {
			msg := "Nenhuma Echo Dot encontrada ainda. Finalize o login da Amazon em Configurações -> Dispositivos e Serviços -> Alexa Media Player no HA."
			if len(players) == 0 {
				return 0, fmt.Errorf("%s", msg)
			}
			addLog("WARN", msg)
		} else {
			if err := callHAService("notify", "alexa_media", map[string]interface{}{
				"target":  alexaTargets,
				"message": clean,
				"data":    map[string]interface{}{"type": "announce"},
			}); err != nil {
				addLog("WARN", fmt.Sprintf("Falha ao enviar aviso Alexa (%v): %v", alexaTargets, err))
				if len(players) == 0 {
					return 0, fmt.Errorf("falha ao anunciar na Alexa: %w", err)
				}
			} else {
				addLog("VOICE", fmt.Sprintf("Aviso enviado para Alexa (%v): %s", alexaTargets, clean))
			}
		}
	}

	return len(mp3Bytes), nil
}

func startRadioOnMDZ16(targetURL string) error {
	return startRadioOnTarget(targetURL, "")
}

func startRadioOnTarget(targetURL, destino string) error {
	targetURL = strings.TrimSpace(targetURL)
	if !strings.HasPrefix(targetURL, "http://") && !strings.HasPrefix(targetURL, "https://") {
		return fmt.Errorf("URL inválida: precisa começar com http:// ou https://")
	}

	players, includeAlexa := resolveAudioTargets(destino)
	if len(players) == 0 && includeAlexa {
		return fmt.Errorf("Echo Dot (Alexa) não aceita streaming de URL local/DLNA — use a Alexa para avisos/voz do Herbie e escolha Caixa Xiaomi, Banheiro (Nest) ou TVs para rádios")
	}

	mdz16Mu.Lock()
	for _, p := range players {
		mdz16PlayerURLs[p] = targetURL
	}
	mdz16RadioURL = targetURL
	mdz16LastAction = time.Now()
	mdz16Mu.Unlock()

	var wg sync.WaitGroup
	var errMu sync.Mutex
	var errs []string
	successCount := 0
	ts := time.Now().UnixMilli()

	for _, p := range players {
		wg.Add(1)
		go func(player string) {
			defer wg.Done()
			preparePlayerForNewMedia(player)
			proxyURL := fmt.Sprintf("%s/api/mdz16/radio.mp3?player=%s&t=%d", haLocalBaseURL, url.QueryEscape(player), ts)
			err := callHAService("media_player", "play_media", map[string]interface{}{
				"entity_id":          player,
				"media_content_id":   proxyURL,
				"media_content_type": "music",
				"extra": map[string]interface{}{
					"title": "Rádio Web",
				},
			})
			errMu.Lock()
			if err != nil {
				errs = append(errs, fmt.Sprintf("%s: %v", player, err))
			} else {
				successCount++
			}
			errMu.Unlock()
		}(p)
	}
	wg.Wait()

	if len(errs) > 0 {
		addLog("WARN", fmt.Sprintf("Algumas saídas falharam ao iniciar rádio (%d/%d ok): %s", successCount, len(players), strings.Join(errs, "; ")))
	}
	if successCount == 0 {
		return fmt.Errorf("falha ao iniciar rádio em %s: %s", strings.Join(players, ", "), strings.Join(errs, "; "))
	}

	addLog("HA", fmt.Sprintf("Centro de Áudio (%s) tocando rádio via proxy: %s", strings.Join(players, ", "), targetURL))
	return nil
}

func stopRadioOnMDZ16() error {
	return stopAudioOnTarget("Todas")
}

func stopAudioOnTarget(destino string) error {
	trimmed := strings.TrimSpace(destino)
	var players []string
	stopAll := trimmed == "" || strings.EqualFold(trimmed, "Todas") || strings.EqualFold(trimmed, "Todas + Alexa") || strings.EqualFold(trimmed, "tudo") || strings.EqualFold(trimmed, "casa")
	if stopAll {
		players = []string{"media_player.caixa_xiaomi", "media_player.google_nest", "media_player.smart_tv", "media_player.tv_sala_3"}
	} else {
		var includeAlexa bool
		players, includeAlexa = resolveAudioTargets(trimmed)
		if len(players) == 0 && includeAlexa {
			players = discoverAlexaPlayers()
		}
	}

	mdz16Mu.Lock()
	if stopAll {
		cancelAllRadioStreamsLocked()
	} else {
		for _, p := range players {
			cancelRadioStreamLocked(p)
		}
	}
	mdz16Mu.Unlock()

	var wg sync.WaitGroup
	for _, p := range players {
		wg.Add(1)
		go func(player string) {
			defer wg.Done()
			if err := callHAService("media_player", "media_stop", map[string]interface{}{"entity_id": player}); err != nil {
				if player == mdz16MediaPlayerEntity && strings.Contains(strings.ToLower(err.Error()), "does not support") {
					_ = callHAService("shell_command", "mdz16_comando", map[string]interface{}{"comando": "stop"})
				}
			}
		}(p)
	}
	wg.Wait()

	addLog("HA", fmt.Sprintf("Centro de Áudio parado (%s)", strings.Join(players, ", ")))
	return nil
}

func calcSteppedVolume(curLvl float64, delta int) int {
	if curLvl < 0 {
		curLvl = 0
	} else if curLvl > 1 {
		curLvl = 1
	}
	curPct := int(math.Round(curLvl * 100.0))
	base := int(math.Round(float64(curPct)/10.0)) * 10
	next := base + delta
	if next < 0 {
		return 0
	}
	if next > 100 {
		return 100
	}
	return next
}

func stepVolumeOnTarget(delta int, destino string, preferPlaying bool) (map[string]int, error) {
	states := getHAEntities()
	stateMap := make(map[string]HAEntityState, len(states))
	for _, st := range states {
		stateMap[st.EntityID] = st
	}

	var targets []string
	if preferPlaying {
		seen := make(map[string]bool)
		candidates := append([]string{}, knownAudioPlayers...)
		for _, ap := range discoverAlexaPlayers() {
			candidates = append(candidates, ap)
		}
		for _, p := range candidates {
			if seen[p] {
				continue
			}
			seen[p] = true
			if st, ok := stateMap[p]; ok {
				if strings.EqualFold(st.State, "playing") || strings.EqualFold(st.State, "buffering") {
					targets = append(targets, p)
				}
			}
		}
	}

	if len(targets) == 0 {
		players, includeAlexa := resolveAudioTargets(destino)
		targets = append(targets, players...)
		if includeAlexa {
			targets = append(targets, discoverAlexaPlayers()...)
		}
	}
	if len(targets) == 0 {
		return nil, fmt.Errorf("nenhuma saída disponível para ajustar volume")
	}

	applied := make(map[string]int)
	var mu sync.Mutex
	var errs []string
	var wg sync.WaitGroup

	for _, p := range targets {
		wg.Add(1)
		go func(player string) {
			defer wg.Done()
			curLvl := 0.30
			if st, ok := stateMap[player]; ok {
				if v, okV := st.Attributes["volume_level"].(float64); okV {
					curLvl = v
				}
			}
			nextPct := calcSteppedVolume(curLvl, delta)
			err := callHAService("media_player", "volume_set", map[string]interface{}{
				"entity_id":    player,
				"volume_level": float64(nextPct) / 100.0,
			})
			mu.Lock()
			if err != nil {
				errs = append(errs, fmt.Sprintf("%s: %v", player, err))
			} else {
				applied[player] = nextPct
			}
			mu.Unlock()
		}(p)
	}
	wg.Wait()

	if len(applied) == 0 && len(errs) > 0 {
		return nil, fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return applied, nil
}

func setVolumeOnTarget(vol int, destino string) error {
	if vol < 0 {
		vol = 0
	} else if vol > 100 {
		vol = 100
	}
	players, includeAlexa := resolveAudioTargets(destino)
	if includeAlexa {
		players = append(players, discoverAlexaPlayers()...)
	}
	if len(players) == 0 {
		return fmt.Errorf("nenhuma saída disponível para ajustar volume")
	}

	lvl := float64(vol) / 100.0
	var wg sync.WaitGroup
	var errMu sync.Mutex
	var errs []string
	okCount := 0
	for _, p := range players {
		wg.Add(1)
		go func(player string) {
			defer wg.Done()
			if err := callHAService("media_player", "volume_set", map[string]interface{}{"entity_id": player, "volume_level": lvl}); err != nil {
				errMu.Lock()
				errs = append(errs, fmt.Sprintf("%s: %v", player, err))
				errMu.Unlock()
			} else {
				mdz16Mu.Lock()
				mdz16ExplicitVolAt[player] = time.Now()
				mdz16Mu.Unlock()
				errMu.Lock()
				okCount++
				errMu.Unlock()
			}
		}(p)
	}
	wg.Wait()
	if okCount == 0 && len(errs) > 0 {
		return fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return nil
}

func handleMDZ16RadioStream(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	playerKey := strings.TrimSpace(r.URL.Query().Get("player"))
	if playerKey == "" {
		playerKey = mdz16MediaPlayerEntity
	}

	addLog("INFO", fmt.Sprintf("MDZ-16 radio req: %s %s player=%s UA=%q Range=%q", r.Method, r.URL.Path, playerKey, r.UserAgent(), r.Header.Get("Range")))

	targetURL := strings.TrimSpace(r.URL.Query().Get("url"))
	if targetURL == "" {
		mdz16Mu.Lock()
		if pURL := strings.TrimSpace(mdz16PlayerURLs[playerKey]); pURL != "" {
			targetURL = pURL
		} else {
			targetURL = mdz16RadioURL
		}
		mdz16Mu.Unlock()
	}

	if !strings.HasPrefix(targetURL, "http://") && !strings.HasPrefix(targetURL, "https://") {
		http.Error(w, "URL inválida ou não definida (use ?url=http(s)://...)", http.StatusBadRequest)
		return
	}

	if r.Method == http.MethodHead {
		w.Header().Set("Content-Type", "audio/mpeg")
		w.Header().Set("Accept-Ranges", "none")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		return
	}

	if r.Method == http.MethodGet {
		if rng := strings.TrimSpace(r.Header.Get("Range")); rng != "" && rng != "bytes=0-" {
			http.Error(w, "Range not satisfiable", http.StatusRequestedRangeNotSatisfiable)
			return
		}
	}

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	cmd := exec.CommandContext(
		ctx,
		"ffmpeg",
		"-hide_banner", "-loglevel", "error",
		"-reconnect", "1",
		"-reconnect_streamed", "1",
		"-reconnect_delay_max", "5",
		"-user_agent", "Mozilla/5.0",
		"-i", targetURL,
		"-vn",
		"-acodec", "libmp3lame",
		"-b:a", "128k",
		"-ar", "44100",
		"-ac", "2",
		"-write_xing", "0",
		"-f", "mp3",
		"pipe:1",
	)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		http.Error(w, "Erro ao abrir pipe ffmpeg", http.StatusInternalServerError)
		return
	}
	var errBuf bytes.Buffer
	cmd.Stderr = &errBuf

	if err := cmd.Start(); err != nil {
		http.Error(w, fmt.Sprintf("Erro ao iniciar ffmpeg: %v", err), http.StatusInternalServerError)
		return
	}

	defer func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}()

	prebuf := make([]byte, 32768)
	firstN, firstErr := io.ReadFull(stdout, prebuf)
	if firstN <= 0 || (firstErr != nil && firstErr != io.ErrUnexpectedEOF && firstErr != io.EOF) {
		msg := strings.TrimSpace(errBuf.String())
		if msg == "" && firstErr != nil {
			msg = firstErr.Error()
		}
		addLog("WARN", fmt.Sprintf("Falha upstream rádio MDZ-16 (%s): %s", targetURL, msg))
		http.Error(w, "Falha ao conectar na rádio de origem: "+msg, http.StatusBadGateway)
		return
	}

	mdz16Mu.Lock()
	cancelRadioStreamLocked(playerKey)
	mdz16RadioStreamIDs[playerKey]++
	myID := mdz16RadioStreamIDs[playerKey]
	mdz16RadioCancels[playerKey] = cancel
	mdz16Mu.Unlock()

	defer func() {
		mdz16Mu.Lock()
		if mdz16RadioStreamIDs[playerKey] == myID {
			delete(mdz16RadioCancels, playerKey)
		}
		mdz16Mu.Unlock()
	}()

	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "Hijacker não suportado", http.StatusInternalServerError)
		return
	}
	conn, bufrw, hErr := hj.Hijack()
	if hErr != nil {
		addLog("WARN", fmt.Sprintf("Erro hijack rádio MDZ-16: %v", hErr))
		return
	}
	defer conn.Close()

	header := "HTTP/1.1 200 OK\r\n" +
		"Content-Type: audio/mpeg\r\n" +
		"Accept-Ranges: none\r\n" +
		"Cache-Control: no-store\r\n" +
		"Connection: close\r\n\r\n"
	if _, err := bufrw.WriteString(header); err != nil {
		return
	}
	if _, err := bufrw.Write(prebuf[:firstN]); err != nil {
		return
	}
	if err := bufrw.Flush(); err != nil {
		return
	}

	totalSent := int64(firstN)
	var streamErr error
	buf := make([]byte, 8192)
	for {
		if ctx.Err() != nil {
			streamErr = ctx.Err()
			break
		}
		n, readErr := stdout.Read(buf)
		if n > 0 {
			nw, writeErr := conn.Write(buf[:n])
			totalSent += int64(nw)
			if writeErr != nil {
				streamErr = writeErr
				break
			}
		}
		if readErr != nil {
			streamErr = readErr
			if readErr != io.EOF && ctx.Err() == nil && errBuf.Len() > 0 {
				addLog("WARN", fmt.Sprintf("Proxy rádio MDZ-16 encerrado: %s", strings.TrimSpace(errBuf.String())))
			}
			break
		}
	}
	addLog("INFO", fmt.Sprintf("MDZ-16 radio stream encerrado após %d bytes (err=%v)", totalSent, streamErr))
}

func handleMDZ16Radios(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(mdz16Favorites)
}

func handleMDZ16PlayRadio(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		URL    string `json:"url"`
		Name   string `json:"name"`
		Target string `json:"target"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "JSON inválido", http.StatusBadRequest)
		return
	}
	targetURL := strings.TrimSpace(req.URL)
	favName := strings.TrimSpace(req.Name)
	if targetURL == "" && favName != "" {
		resolved, ok := findMDZ16Favorite(favName)
		if !ok {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"status": "error", "error": fmt.Sprintf("Rádio favorita desconhecida: %s", favName)})
			return
		}
		targetURL = resolved
	}
	if err := startRadioOnTarget(targetURL, req.Target); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"status": "error", "error": err.Error()})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"status": "ok", "url": targetURL, "name": favName, "target": strings.TrimSpace(req.Target)})
}

func handleMDZ16Stop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Target string `json:"target"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req)
	_, _ = io.Copy(io.Discard, r.Body)
	if err := stopAudioOnTarget(req.Target); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"status": "error", "error": err.Error()})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"status": "ok", "target": strings.TrimSpace(req.Target)})
}

func handleMDZ16Volume(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Volume        int    `json:"volume"`
		Delta         int    `json:"delta"`
		PreferPlaying bool   `json:"prefer_playing"`
		Target        string `json:"target"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "JSON inválido", http.StatusBadRequest)
		return
	}
	if req.Delta != 0 {
		applied, err := stepVolumeOnTarget(req.Delta, req.Target, req.PreferPlaying)
		if err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"status": "error", "error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"status":         "ok",
			"delta":          req.Delta,
			"prefer_playing": req.PreferPlaying,
			"applied":        applied,
		})
		return
	}
	if err := setVolumeOnTarget(req.Volume, req.Target); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"status": "error", "error": err.Error()})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"status": "ok", "volume": req.Volume, "target": strings.TrimSpace(req.Target)})
}

func handleMDZ16TTSWav(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	mdz16Mu.Lock()
	wav := make([]byte, len(mdz16TTSWav))
	copy(wav, mdz16TTSWav)
	mdz16Mu.Unlock()

	if len(wav) == 0 {
		http.Error(w, "Nenhum TTS WAV em memória", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "audio/wav")
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(w, r, "tts.wav", time.Time{}, bytes.NewReader(wav))
}

func handleMDZ16TTSMp3(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	mdz16Mu.Lock()
	mp3 := make([]byte, len(mdz16TTSMp3))
	copy(mp3, mdz16TTSMp3)
	mdz16Mu.Unlock()

	if len(mp3) == 0 {
		http.Error(w, "Nenhum TTS MP3 em memória", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "audio/mpeg")
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(w, r, "tts.mp3", time.Time{}, bytes.NewReader(mp3))
}

func handleMDZ16Ask(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	reqStart := time.Now()
	settingsMu.RLock()
	chatID := strings.TrimSpace(settings.AdminChatID)
	settingsMu.RUnlock()
	if chatID == "" {
		chatID = "mdz16"
	}

	userName := "Jhonatan"
	ct := strings.ToLower(r.Header.Get("Content-Type"))

	var reply string
	var modelUsed string
	var tokensUsed int64
	var userMsgLog string
	var targetDestino string

	if strings.HasPrefix(ct, "audio/") || strings.HasPrefix(ct, "application/octet-stream") {
		rawBytes, err := io.ReadAll(io.LimitReader(r.Body, 10*1024*1024))
		if err != nil || len(rawBytes) < 64 {
			http.Error(w, "Áudio vazio ou inválido", http.StatusBadRequest)
			return
		}
		oggBytes := rawBytes
		if !strings.Contains(ct, "ogg") {
			var convErr error
			oggBytes, convErr = convertWavToOgg(rawBytes)
			if convErr != nil {
				http.Error(w, convErr.Error(), http.StatusBadRequest)
				return
			}
		}
		res, err := callGeminiAI(chatID, userName, "", oggBytes)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		reply = strings.TrimSpace(reTranscricao.ReplaceAllString(res.SpokenText, ""))
		modelUsed = res.ModelUsed
		tokensUsed = res.TokensUsed
		userMsgLog = res.Transcript
		if userMsgLog == "" {
			userMsgLog = "[PTT Caixa MDZ-16]"
		}
	} else {
		var req struct {
			Text      string `json:"text"`
			User      string `json:"user"`
			SpeakOnly bool   `json:"speak_only"`
			Target    string `json:"target"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "JSON inválido", http.StatusBadRequest)
			return
		}
		targetDestino = strings.TrimSpace(req.Target)
		if strings.TrimSpace(req.User) != "" {
			userName = strings.TrimSpace(req.User)
		}
		text := strings.TrimSpace(req.Text)
		if text == "" {
			http.Error(w, "Campo 'text' vazio", http.StatusBadRequest)
			return
		}
		userMsgLog = text
		if req.SpeakOnly {
			reply = text
		} else {
			aiPrompt := text
			if targetDestino != "" {
				aiPrompt = fmt.Sprintf("[Saída selecionada no painel: %s] %s", targetDestino, text)
			}
			res, err := callGeminiAI(chatID, userName, aiPrompt, nil)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			reply = strings.TrimSpace(reTranscricao.ReplaceAllString(res.SpokenText, ""))
			modelUsed = res.ModelUsed
			tokensUsed = res.TokensUsed
		}
	}

	mdz16Mu.Lock()
	toolHandled := mdz16LastAction.After(reqStart)
	mdz16Mu.Unlock()

	if toolHandled {
		saveConversationRecord(chatID, userName, "MDZ-16", userMsgLog, reply, modelUsed, tokensUsed)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"status":         "ok",
			"reply":          reply,
			"spoken_by_tool": true,
		})
		return
	}

	wavLen, err := speakTextOnTarget(reply, targetDestino)
	if err != nil {
		addLog("WARN", fmt.Sprintf("Erro ao falar resposta na MDZ-16: %v", err))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"status": "error",
			"reply":  reply,
			"error":  err.Error(),
		})
		return
	}

	saveConversationRecord(chatID, userName, "MDZ-16", userMsgLog, reply, modelUsed, tokensUsed)
	addLog("VOICE", fmt.Sprintf("Resposta falada na MDZ-16 (%d bytes WAV): %s", wavLen, reply))

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"status":    "ok",
		"reply":     reply,
		"wav_bytes": wavLen,
	})
}
