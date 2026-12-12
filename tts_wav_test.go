package main

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestExtractGeminiPCM_StripsTrailingJUMBChunk(t *testing.T) {
	// Monta um WAV sintético 24kHz mono 16-bit com 4800 bytes de PCM + chunk "jumb" C2PA após o chunk data
	pcm := make([]byte, 4800)
	for i := 0; i < len(pcm); i += 2 {
		binary.LittleEndian.PutUint16(pcm[i:i+2], uint16((i*37)%1000))
	}

	var wav bytes.Buffer
	jumbPayload := bytes.Repeat([]byte{0xFF, 0x7F}, 1500) // 3000 bytes de ruído se lidos como PCM
	riffSize := 4 + (8 + 16) + (8 + len(pcm)) + (8 + len(jumbPayload))

	wav.WriteString("RIFF")
	_ = binary.Write(&wav, binary.LittleEndian, uint32(riffSize))
	wav.WriteString("WAVE")

	wav.WriteString("fmt ")
	_ = binary.Write(&wav, binary.LittleEndian, uint32(16))
	_ = binary.Write(&wav, binary.LittleEndian, uint16(1))
	_ = binary.Write(&wav, binary.LittleEndian, uint16(1))
	_ = binary.Write(&wav, binary.LittleEndian, uint32(24000))
	_ = binary.Write(&wav, binary.LittleEndian, uint32(48000))
	_ = binary.Write(&wav, binary.LittleEndian, uint16(2))
	_ = binary.Write(&wav, binary.LittleEndian, uint16(16))

	wav.WriteString("data")
	_ = binary.Write(&wav, binary.LittleEndian, uint32(len(pcm)))
	wav.Write(pcm)

	wav.WriteString("jumb")
	_ = binary.Write(&wav, binary.LittleEndian, uint32(len(jumbPayload)))
	wav.Write(jumbPayload)

	gotPCM, rate, ch := extractGeminiPCM(wav.Bytes(), "audio/wav")
	if len(gotPCM) != 4800 {
		t.Fatalf("esperado 4800 bytes de PCM, obtido %d", len(gotPCM))
	}
	if rate != 24000 {
		t.Fatalf("esperado sample rate 24000, obtido %d", rate)
	}
	if ch != 1 {
		t.Fatalf("esperado 1 canal, obtido %d", ch)
	}
	if !bytes.Equal(gotPCM, pcm) {
		t.Fatalf("PCM extraído difere do chunk data original")
	}
}

func TestExtractGeminiPCM_RawPCMWithRateMime(t *testing.T) {
	raw := make([]byte, 1025) // tamanho ímpar para validar alinhamento par
	raw[0] = 0x12
	raw[1] = 0x34

	gotPCM, rate, ch := extractGeminiPCM(raw, "audio/L16;codec=pcm;rate=24000")
	if len(gotPCM) != 1024 {
		t.Fatalf("esperado 1024 bytes alinhados, obtido %d", len(gotPCM))
	}
	if rate != 24000 {
		t.Fatalf("esperado rate 24000, obtido %d", rate)
	}
	if ch != 1 {
		t.Fatalf("esperado 1 canal, obtido %d", ch)
	}
}
