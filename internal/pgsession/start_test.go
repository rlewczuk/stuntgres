package pgsession

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/session"
)

func TestPGSessionStartNameCapture(t *testing.T) {
	for _, raw := range []string{strings.Repeat("\xe9", 16), strings.Repeat("\xe9", 63), strings.Repeat("\xe9", 64), strings.Repeat("a", 62) + "\xe9tail"} {
		t.Run(fmt.Sprintf("%x", raw), func(t *testing.T) {
			e := engine.New()
			s, notice, err := Start(context.Background(), StartConfig{Engine: e, ID: 1, Role: "postgres", Defaults: map[string]string{"application_name": raw, "client_encoding": "LATIN1"}, Known: map[string]struct{}{"application_name": {}, "client_encoding": {}}})
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				s.RequestEnd(session.CleanClose)
				if err := s.WaitEnd(context.Background()); err != nil {
					t.Error(err)
				}
			}()
			want := strings.Repeat(`\xe9`, len(raw))
			switch {
			case len(raw) == 64:
				want = strings.Repeat(`\xe9`, 63)
			case strings.HasPrefix(raw, "a"):
				want = strings.Repeat("a", 62)
			}
			if (notice != nil) != (len(raw) > 63) || s.Settings.Defaults["application_name"] != want ||
				s.Settings.DefaultTyped["application_name"].Text != want || !s.Settings.ProviderDefaults["application_name"] ||
				s.Settings.DefaultSources["application_name"] != session.DefaultSourceClient {
				t.Fatalf("typed startup capture value=%x typed=%x notice=%+v want=%x", s.Settings.Defaults["application_name"], s.Settings.DefaultTyped["application_name"].Text, notice, want)
			}
			retained := s.Settings.DefaultTyped["application_name"]
			s.Settings.Mu.Lock()
			s.Mu.Lock()
			s.Settings.Values["application_name"] = "changed"
			s.Settings.ResetAllLocked(e.Settings)
			got := s.Settings.Value("application_name")
			s.Mu.Unlock()
			s.Settings.Mu.Unlock()
			if got != want || !reflect.DeepEqual(s.Settings.DefaultTyped["application_name"], retained) {
				t.Fatal("reset reparsed expanded NAME or mutated typed capture", got)
			}
		})
	}
}
