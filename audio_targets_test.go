package main

import (
	"reflect"
	"strings"
	"testing"
)

func TestResolveAudioTargets(t *testing.T) {
	cases := []struct {
		input      string
		wantPlayer []string
		wantAlexa  bool
	}{
		{"", []string{"media_player.caixa_xiaomi"}, false},
		{"Caixa Xiaomi", []string{"media_player.caixa_xiaomi"}, false},
		{"Banheiro (Nest)", []string{"media_player.google_nest"}, false},
		{"banheiro", []string{"media_player.google_nest"}, false},
		{"TV do Quarto", []string{"media_player.smart_tv"}, false},
		{"TV da Sala", []string{"media_player.tv_sala_3"}, false},
		{"Caixa + Banheiro", []string{"media_player.caixa_xiaomi", "media_player.google_nest"}, false},
		{"Todas", []string{"media_player.caixa_xiaomi", "media_player.google_nest", "media_player.smart_tv"}, false},
		{"Alexa (Echo Dot)", nil, true},
		{"Todas + Alexa", []string{"media_player.caixa_xiaomi", "media_player.google_nest"}, true},
		{"Caixa Xiaomi, Banheiro (Nest), Alexa (Echo Dot)", []string{"media_player.caixa_xiaomi", "media_player.google_nest"}, true},
		{"Caixa Xiaomi, Caixa Xiaomi, TV da Sala", []string{"media_player.caixa_xiaomi", "media_player.tv_sala_3"}, false},
		{"media_player.google_nest", []string{"media_player.google_nest"}, false},
	}

	for _, tc := range cases {
		gotPlayers, gotAlexa := resolveAudioTargets(tc.input)
		if !reflect.DeepEqual(gotPlayers, tc.wantPlayer) || gotAlexa != tc.wantAlexa {
			t.Fatalf("resolveAudioTargets(%q) = (%v, %v), want (%v, %v)",
				tc.input, gotPlayers, gotAlexa, tc.wantPlayer, tc.wantAlexa)
		}
	}
}

func TestFormatWeatherForecastLines(t *testing.T) {
	items := []weatherForecastItem{
		{
			Datetime:                 "2026-12-14T10:00:00Z",
			Condition:                "rainy",
			Temperature:              29.4,
			TempLow:                  20.7,
			PrecipitationProbability: 88,
			Precipitation:            34.6,
		},
		{
			Datetime:    "2026-12-15T10:00:00Z",
			Condition:   "sunny",
			Temperature: 31.0,
			TempLow:     19.0,
		},
	}
	got := formatWeatherForecastLines(items)
	if !strings.Contains(got, "Seg 14/12: chuva, mín 21°C / máx 29°C, chuva 88% (34.6mm)") {
		t.Fatalf("unexpected forecast line 1: %s", got)
	}
	if !strings.Contains(got, "Ter 15/12: ensolarado, mín 19°C / máx 31°C") {
		t.Fatalf("unexpected forecast line 2: %s", got)
	}
}

func TestCalcSteppedVolume(t *testing.T) {
	cases := []struct {
		curLvl float64
		delta  int
		want   int
	}{
		{0.30, 10, 40},
		{0.30, -10, 20},
		{0.28, 10, 40},
		{0.28, -10, 20},
		{0.29, 10, 40},
		{0.31, -10, 20},
		{0.0, -10, 0},
		{0.0, 10, 10},
		{1.0, 10, 100},
		{0.95, 10, 100},
		{1.0, -10, 90},
	}
	for _, tc := range cases {
		if got := calcSteppedVolume(tc.curLvl, tc.delta); got != tc.want {
			t.Fatalf("calcSteppedVolume(%v, %d) = %d, want %d", tc.curLvl, tc.delta, got, tc.want)
		}
	}
}

func TestNewFavoritesExist(t *testing.T) {
	for _, name := range []string{"K-LOVE Pop", "Air1", "ChristianRock.net"} {
		if url, ok := findMDZ16Favorite(name); !ok || url == "" {
			t.Fatalf("favorite %q missing or empty", name)
		}
	}
}
