package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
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
	mdz16Mu            sync.Mutex
	mdz16RadioURL      string
	mdz16RadioCancel   context.CancelFunc
	mdz16RadioStreamID uint64
	mdz16TTSWav        []byte
	mdz16TTSMp3        []byte
	mdz16LastAction    time.Time
)

type MDZ16RadioFavorite struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

var mdz16Favorites = []MDZ16RadioFavorite{
	{Name: "CC247", URL: "https://26283.live.streamtheworld.com/CC247AAC.aac"},
	{Name: "K-LOVE", URL: "https://maestro.emfcdn.com/stream_for/k-love/airable/aac"},
	{Name: "K-LOVE 2000s", URL: "https://maestro.emfcdn.com/stream_for/k-love-2000s/airable/aac"},
	{Name: "K-LOVE 90s", URL: "https://maestro.emfcdn.com/stream_for/k-love-90s/airable/aac"},
	{Name: "K-LOVE 80s", URL: "https://maestro.emfcdn.com/stream_for/k-love-80s/airable/aac"},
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

func speakTextOnMDZ16(text string) (int, error) {
	clean := strings.TrimSpace(reTranscricao.ReplaceAllString(text, ""))
	if clean == "" {
		return 0, fmt.Errorf("texto vazio para falar na MDZ-16")
	}

	rawAudio, err := generateTTSAudio(clean)
	if err != nil {
		return 0, fmt.Errorf("erro TTS: %w", err)
	}

	mp3Bytes, err := convertAudioToMDZ16Mp3(rawAudio)
	if err != nil {
		return 0, err
	}

	mdz16Mu.Lock()
	if mdz16RadioCancel != nil {
		mdz16RadioCancel()
		mdz16RadioCancel = nil
	}
	mdz16TTSMp3 = mp3Bytes
	mdz16LastAction = time.Now()
	mdz16Mu.Unlock()

	ttsURL := fmt.Sprintf("%s/api/mdz16/tts.mp3?t=%d", haLocalBaseURL, time.Now().UnixMilli())
	err = callHAService("media_player", "play_media", map[string]interface{}{
		"entity_id":          mdz16MediaPlayerEntity,
		"media_content_id":   ttsURL,
		"media_content_type": "music",
		"extra": map[string]interface{}{
			"title": "Herbie",
		},
	})
	if err != nil {
		return len(mp3Bytes), fmt.Errorf("falha ao tocar TTS via DLNA na MDZ-16: %w", err)
	}
	return len(mp3Bytes), nil
}

func startRadioOnMDZ16(targetURL string) error {
	targetURL = strings.TrimSpace(targetURL)
	if !strings.HasPrefix(targetURL, "http://") && !strings.HasPrefix(targetURL, "https://") {
		return fmt.Errorf("URL inválida: precisa começar com http:// ou https://")
	}

	mdz16Mu.Lock()
	if mdz16RadioCancel != nil {
		mdz16RadioCancel()
		mdz16RadioCancel = nil
	}
	mdz16RadioURL = targetURL
	mdz16LastAction = time.Now()
	mdz16Mu.Unlock()

	proxyURL := fmt.Sprintf("%s/api/mdz16/radio.mp3?t=%d", haLocalBaseURL, time.Now().UnixMilli())
	err := callHAService("media_player", "play_media", map[string]interface{}{
		"entity_id":          mdz16MediaPlayerEntity,
		"media_content_id":   proxyURL,
		"media_content_type": "music",
		"extra": map[string]interface{}{
			"title": "Rádio Web",
		},
	})
	if err != nil {
		return fmt.Errorf("falha ao iniciar rádio via DLNA na MDZ-16: %w", err)
	}
	addLog("HA", fmt.Sprintf("MDZ-16 (DLNA) tocando rádio via proxy: %s", targetURL))
	return nil
}

func stopRadioOnMDZ16() error {
	mdz16Mu.Lock()
	if mdz16RadioCancel != nil {
		mdz16RadioCancel()
		mdz16RadioCancel = nil
	}
	mdz16Mu.Unlock()

	if err := callHAService("media_player", "media_stop", map[string]interface{}{"entity_id": mdz16MediaPlayerEntity}); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "does not support") {
			_ = callHAService("shell_command", "mdz16_comando", map[string]interface{}{"comando": "stop"})
			addLog("HA", "MDZ-16 (DLNA) já estava parada; fallback stop enviado")
			return nil
		}
		return fmt.Errorf("falha ao parar MDZ-16 via DLNA: %w", err)
	}
	addLog("HA", "MDZ-16 (DLNA) parada (media_stop)")
	return nil
}

func handleMDZ16RadioStream(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	addLog("INFO", fmt.Sprintf("MDZ-16 radio req: %s %s UA=%q Range=%q", r.Method, r.URL.Path, r.UserAgent(), r.Header.Get("Range")))

	targetURL := strings.TrimSpace(r.URL.Query().Get("url"))
	if targetURL == "" {
		mdz16Mu.Lock()
		targetURL = mdz16RadioURL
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
	mdz16Mu.Lock()
	if mdz16RadioCancel != nil {
		mdz16RadioCancel()
	}
	mdz16RadioStreamID++
	myID := mdz16RadioStreamID
	mdz16RadioCancel = cancel
	mdz16Mu.Unlock()

	defer func() {
		cancel()
		mdz16Mu.Lock()
		if mdz16RadioStreamID == myID {
			mdz16RadioCancel = nil
		}
		mdz16Mu.Unlock()
	}()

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
		URL  string `json:"url"`
		Name string `json:"name"`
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
	if err := startRadioOnMDZ16(targetURL); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"status": "error", "error": err.Error()})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"status": "ok", "url": targetURL, "name": favName})
}

func handleMDZ16Stop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	_, _ = io.Copy(io.Discard, r.Body)
	if err := stopRadioOnMDZ16(); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"status": "error", "error": err.Error()})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"status": "ok"})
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
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "JSON inválido", http.StatusBadRequest)
			return
		}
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
			res, err := callGeminiAI(chatID, userName, text, nil)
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

	wavLen, err := speakTextOnMDZ16(reply)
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
