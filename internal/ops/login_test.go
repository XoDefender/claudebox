package ops

import (
	"strings"
	"testing"
)

func TestFindLoginURL(t *testing.T) {
	pane := `Welcome to Claude Code
Opening browser to sign in…
Browser didn't open? Use the url below to sign in:

https://claude.ai/oauth/authorize?code=true&client_id=9d1c250a&response_type=code&redirect_uri=https%3A%2F%2Fplatform.claude.com%2Foauth%2Fcode%2Fcallback&scope=user%3Ainference&code_challenge=abc&code_challenge_method=S256&state=XyZ123

Paste code here if prompted >`
	got := FindLoginURL(pane)
	if !strings.HasPrefix(got, "https://claude.ai/oauth/authorize?code=true") || !strings.HasSuffix(got, "state=XyZ123") {
		t.Fatalf("ссылка: %q", got)
	}
	if FindLoginURL("Loading…") != "" {
		t.Fatal("ссылка в выводе без ссылки")
	}
	// Так печатает claude auth login в Claude Code 2.1 (проверено в tmux без браузера).
	short := "Opening browser to sign in…\nIf the browser didn't open, visit:\nhttps://claude.ai/oauth/authorize?z-mI3A4n1Y457P281T21RIcl2izBzEFwlITbo1B1-s62U\nPaste code here if prompted >"
	if got := FindLoginURL(short); got != "https://claude.ai/oauth/authorize?z-mI3A4n1Y457P281T21RIcl2izBzEFwlITbo1B1-s62U" {
		t.Fatalf("короткая ссылка: %q", got)
	}
	if FindLoginURL("https://claude.ai/oauth/authorize?z") != "" {
		t.Fatal("обрывок ссылки принят")
	}
}

func TestFindCallback(t *testing.T) {
	manual := `[{"type":"page","url":"chrome://newtab/"},
{"type":"page","url":"https://platform.claude.com/oauth/code/callback?code=AbC-123_x&state=XyZ123"}]`
	cb, ok := FindCallback([]byte(manual))
	if !ok || cb.Local || cb.Code != "AbC-123_x" || cb.State != "XyZ123" {
		t.Fatalf("ручной код: %+v %v", cb, ok)
	}
	local := `[{"type":"page","url":"http://localhost:54545/callback?code=abc&state=s"}]`
	cb, ok = FindCallback([]byte(local))
	if !ok || !cb.Local || cb.URL != "http://localhost:54545/callback?code=abc&state=s" {
		t.Fatalf("localhost: %+v %v", cb, ok)
	}
	for _, none := range []string{`[]`, `not json`, `[{"type":"page","url":"https://claude.ai/login"}]`,
		`[{"type":"page","url":"https://platform.claude.com/oauth/code/callback?error=access_denied"}]`,
		// Промежуточные шаги входа через Google и чужие сайты — не код Claude Code.
		`[{"type":"page","url":"https://claude.ai/login/google/callback?code=goog&state=s"}]`,
		`[{"type":"page","url":"https://accounts.google.com/signin/oauth/callback?code=goog"}]`,
		`[{"type":"page","url":"https://evil.example/oauth/code/callback?code=x"}]`,
		`[{"type":"page","url":"http://platform.claude.com/oauth/code/callback?code=x"}]`,
		`[{"type":"page","url":"https://claude.ai/oauth/authorize?code=true&client_id=x"}]`} {
		if _, ok := FindCallback([]byte(none)); ok {
			t.Errorf("найден код в %s", none)
		}
	}
}

// К11: блокировка по региону и адрес, закрытый Cloudflare, распознаются до
// входа — по ответу API Anthropic и стране сервера, без ложной тревоги.
func TestParseReach(t *testing.T) {
	cases := []struct {
		api, country string
		blocked      string
		checked      bool
	}{
		{"401 authentication_error", "DE", "", true},
		{"400 invalid_request_error", "NL", "", true},
		{"403 forbidden", "DE", "region", true},
		{"403 ", "FI", "cloudflare", true},
		{"401 authentication_error", "RU", "region", true},
		{"000 ", "", "", false},
		{"", "", "", false},
		{"", "IR", "region", true},
	}
	for _, c := range cases {
		r := ParseReach(c.api, c.country)
		if r.Blocked != c.blocked || r.Checked != c.checked {
			t.Errorf("%q %q: %+v", c.api, c.country, r)
		}
	}
	if !strings.Contains(reachMessage("region"), "выбери другую локацию или провайдера") {
		t.Error(reachMessage("region"))
	}
}

// К11: проверка «вы не робот», которую claude.ai показывает адресу сервера,
// видна по вкладке браузера сервера.
func TestChallengeTab(t *testing.T) {
	yes := []string{
		`[{"type":"page","url":"https://claude.ai/login","title":"Just a moment..."}]`,
		`[{"type":"page","url":"https://claude.ai/oauth/authorize?x","title":"Один момент…"}]`,
	}
	no := []string{
		`[{"type":"page","url":"https://claude.ai/login","title":"Claude"}]`,
		`[{"type":"page","url":"https://example.com/","title":"Just a moment..."}]`,
		`not json`,
	}
	for _, s := range yes {
		if !ChallengeTab([]byte(s)) {
			t.Errorf("проверка не замечена: %s", s)
		}
	}
	for _, s := range no {
		if ChallengeTab([]byte(s)) {
			t.Errorf("ложная проверка: %s", s)
		}
	}
}

func TestParseAuth(t *testing.T) {
	st := ParseAuth(map[string]string{"claude_version": "2.1", "auth_status": `{ "loggedIn": true, "authMethod": "claude.ai", "email": "x@y.z" }`})
	if !st.Installed || !st.LoggedIn || st.Email != "x@y.z" {
		t.Fatalf("%+v", st)
	}
	st = ParseAuth(map[string]string{"claude_version": "2.1", "auth_status": `{"loggedIn": false}`, "credentials": "1"})
	if st.LoggedIn {
		t.Fatalf("статус «не вошёл» перекрыт файлом: %+v", st)
	}
	st = ParseAuth(map[string]string{"claude_version": "2.1", "credentials": "1", "account_email": "q@w.e"})
	if !st.LoggedIn || st.Email != "q@w.e" {
		t.Fatalf("без статуса: %+v", st)
	}
	st = ParseAuth(map[string]string{})
	if st.Installed || st.LoggedIn {
		t.Fatalf("пусто: %+v", st)
	}
}

func TestCountryAndTimezone(t *testing.T) {
	if CountryName("de") != "Германия (DE)" || CountryName("") != "" || CountryName("ZZ") != "ZZ" {
		t.Fatal(CountryName("de"))
	}
	if TimezoneFor("FI") != "Europe/Helsinki" || TimezoneFor("ZZ") != "Etc/UTC" {
		t.Fatal(TimezoneFor("FI"))
	}
	if traceLoc("fl=1 h=claude.ai ip=1.2.3.4 loc=nl tls=TLSv1.3") != "NL" {
		t.Fatal("loc")
	}
}
