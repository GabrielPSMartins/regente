package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha1" //nolint:gosec // G505: TOTP da RFC 6238 usa HMAC-SHA1
	"encoding/base32"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// totpNow é uma implementação independente (do teste) da RFC 6238, para não
// validar o código do auth com ele mesmo.
func totpNow(t *testing.T, uri string, at time.Time) string {
	t.Helper()
	u, err := url.Parse(uri)
	if err != nil {
		t.Fatal(err)
	}
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(u.Query().Get("secret"))
	if err != nil {
		t.Fatal(err)
	}
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(at.Unix()/30)) //nolint:gosec // G115: tempo positivo
	m := hmac.New(sha1.New, key)
	m.Write(msg[:])
	s := m.Sum(nil)
	o := s[19] & 0x0f
	return fmt.Sprintf("%06d", (binary.BigEndian.Uint32(s[o:o+4])&0x7fffffff)%1_000_000)
}

// codeReader entrega o código TOTP calculado a partir da URI já impressa.
type codeReader struct {
	t    *testing.T
	out  *syncBuffer
	uri  *string
	used string // código consumido no cadastro
	done bool
}

var uriRe = regexp.MustCompile(`otpauth://\S+`)

func (r *codeReader) Read(p []byte) (int, error) {
	if r.done {
		return 0, io.EOF
	}
	r.done = true
	*r.uri = uriRe.FindString(r.out.String())
	r.used = totpNow(r.t, *r.uri, time.Now())
	return copy(p, r.used+"\n"), nil
}

func TestAdminCreateUserAndLoginEndToEnd(t *testing.T) {
	vars := map[string]string{
		"REGENTE_DATA_DIR": filepath.Join(t.TempDir(), "dados"), "REGENTE_ADDR": freeAddr(t),
		"REGENTE_KEY_SOURCE": "file", "REGENTE_KEY_FILE": filepath.Join(t.TempDir(), "cfg", "master.key"),
	}
	const pw = "senha comprida de teste" //nolint:gosec // G101: senha fictícia de teste

	// 1. Cadastro pelo CLI.
	e, out, errb := testEnv(vars)
	var uri string
	cr := &codeReader{t: t, out: out, uri: &uri}
	e.stdin = cr
	e.readPassword = func(string) (string, error) { return pw, nil }
	if code := run(context.Background(), []string{"admin", "create-user", "-username", "gabriel", "-role", "admin"}, e); code != exitOK {
		t.Fatalf("create-user: código %d\n%s\n%s", code, out, errb)
	}
	if !strings.Contains(out.String(), "\x1b[40m") || !strings.Contains(out.String(), `"gabriel" criado`) {
		t.Fatalf("saída do cadastro: %s", out)
	}

	// Senhas diferentes são recusadas.
	e2, _, errb2 := testEnv(vars)
	n := 0
	e2.readPassword = func(string) (string, error) { n++; return fmt.Sprint(pw, n), nil }
	if code := run(context.Background(), []string{"admin", "create-user", "-username", "outro"}, e2); code != exitError ||
		!strings.Contains(errb2.String(), "não conferem") {
		t.Fatalf("senhas diferentes: %d %s", code, errb2)
	}

	// 2. Sobe o servidor.
	es, _, errs := testEnv(vars)
	addrc := make(chan net.Addr, 1)
	es.ready = func(a net.Addr) { addrc <- a }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() { done <- run(ctx, []string{"serve"}, es) }()
	defer func() {
		cancel()
		<-done
	}()
	var base string
	select {
	case a := <-addrc:
		base = "http://" + a.String()
	case <-time.After(10 * time.Second):
		t.Fatalf("serve não subiu: %s", errs)
	}

	type result struct {
		StatusCode int
		cookies    []*http.Cookie
	}
	call := func(method, path, body string, hdr map[string]string) (result, string) {
		req, err := http.NewRequestWithContext(context.Background(), method, base+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return result{StatusCode: resp.StatusCode, cookies: resp.Cookies()}, string(b)
	}

	// 3. Sem sessão, nada abre.
	for _, p := range []string{"/api/audit", "/api/secrets", "/api/auth/me"} {
		if resp, _ := call("GET", p, "", nil); resp.StatusCode != 401 {
			t.Fatalf("%s sem sessão: %d", p, resp.StatusCode)
		}
	}

	// 4. Login. O código do cadastro já foi usado: espera o próximo passo se preciso.
	code := totpNow(t, uri, time.Now())
	if code == cr.used {
		code = totpNow(t, uri, time.Now().Add(30*time.Second)) // anti-replay: usa o passo +1, aceito pela janela
	}
	body := fmt.Sprintf(`{"username":"gabriel","password":%q,"totp":%q}`, pw, code)

	// Login vindo de outra origem é barrado pela CrossOriginProtection.
	if resp, _ := call("POST", "/api/auth/login", body, map[string]string{"Sec-Fetch-Site": "cross-site"}); resp.StatusCode != 403 {
		t.Fatalf("login cross-site: %d", resp.StatusCode)
	}

	resp, rb := call("POST", "/api/auth/login", body, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("login: %d %s", resp.StatusCode, rb)
	}
	var sess struct {
		CSRFToken string `json:"csrf_token"`
	}
	_ = json.Unmarshal([]byte(rb), &sess)
	cookie := resp.cookies[0]
	authH := map[string]string{"Cookie": cookie.Name + "=" + cookie.Value, "X-CSRF-Token": sess.CSRFToken}

	// 5. Cofre: cria e lista, sem nunca devolver o valor.
	if resp, b := call("POST", "/api/secrets", `{"name":"GITHUB_TOKEN","value":"ghp_valor_super_secreto_1234"}`, authH); resp.StatusCode != 201 ||
		strings.Contains(b, "super_secreto") {
		t.Fatalf("criar segredo: %d %s", resp.StatusCode, b)
	}
	noCSRF := map[string]string{"Cookie": authH["Cookie"]}
	if resp, _ := call("POST", "/api/secrets", `{"name":"X","value":"y"}`, noCSRF); resp.StatusCode != 403 {
		t.Fatalf("POST sem token CSRF: %d", resp.StatusCode)
	}

	// 5b. Agentes: cria um agente para o usuário logado.
	if resp, b := call("POST", "/api/agents", `{"name":"Revisor","model":"haiku"}`, authH); resp.StatusCode != 201 {
		t.Fatalf("criar agente: %d %s", resp.StatusCode, b)
	}

	// 6. Auditoria registrou e a cadeia confere.
	_, ab := call("GET", "/api/audit?limit=100", "", authH)
	for _, want := range []string{"auth.user.create", "system.start", "auth.login", "vault.secret.create", "agent.create"} {
		if !strings.Contains(ab, want) {
			t.Errorf("auditoria sem %s", want)
		}
	}
	if strings.Contains(ab, "super_secreto") || strings.Contains(ab, pw) {
		t.Fatal("segredo ou senha na auditoria")
	}
	if _, vb := call("GET", "/api/audit/verify", "", authH); !strings.Contains(vb, `"ok":true`) {
		t.Fatalf("verify: %s", vb)
	}

	// 7. Logout derruba a sessão.
	if resp, _ := call("POST", "/api/auth/logout", "", authH); resp.StatusCode != 204 {
		t.Fatalf("logout: %d", resp.StatusCode)
	}
	if resp, _ := call("GET", "/api/auth/me", "", authH); resp.StatusCode != 401 {
		t.Fatalf("me após logout: %d", resp.StatusCode)
	}
}

func TestAdminUsage(t *testing.T) {
	for _, tc := range []struct {
		args []string
		code int
	}{
		{[]string{"admin"}, exitUsage},
		{[]string{"admin", "-h"}, exitOK},
		{[]string{"admin", "xyz"}, exitUsage},
		{[]string{"admin", "create-user", "-nada"}, exitUsage},
	} {
		e, _, _ := testEnv(map[string]string{"HOME": t.TempDir()})
		if code := run(context.Background(), tc.args, e); code != tc.code {
			t.Errorf("%v: código %d, queria %d", tc.args, code, tc.code)
		}
	}
}
