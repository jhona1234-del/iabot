package main

import (
	"reflect"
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
		{"Caixa + Banheiro", []string{"media_player.caixa_xiaomi", "media_player.google_nest"}, false},
		{"Todas", []string{"media_player.caixa_xiaomi", "media_player.google_nest", "media_player.smart_tv"}, false},
		{"Alexa (Echo Dot)", nil, true},
		{"Todas + Alexa", []string{"media_player.caixa_xiaomi", "media_player.google_nest"}, true},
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
