package publishedsite

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

func gatewayContent(t *testing.T, root, id, host, password string) Registration {
	t.Helper()
	site := Registration{ID: id, Host: host, PasswordProtected: password != ""}
	if err := Register(root, DefaultDomain, site); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, id, "public")
	for name, content := range map[string]string{"index.html": id + "_HOME", "post/doc/index.html": id + "_DOCUMENT", "attachments/file.txt": id + "_ATTACHMENT", "index.json": id + "_SEARCH"} {
		file := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if password != "" {
		hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
		if err != nil {
			t.Fatal(err)
		}
		credentials := Credentials{string(hash), base64.RawStdEncoding.EncodeToString([]byte("01234567890123456789012345678901"))}
		if err = Seal(dir, credentials); err != nil {
			t.Fatal(err)
		}
		data, _ := json.Marshal(credentials)
		if err = os.WriteFile(dir+".access.json", data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	return site
}

func gatewayGET(g *Gateway, target string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", target, nil)
	for _, cookie := range cookies {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	g.ServeHTTP(w, r)
	return w
}

func gatewayLogin(g *Gateway, host, password string) *httptest.ResponseRecorder {
	form := url.Values{"password": {password}, "next": {"/post/doc/?mode=read"}}
	r := httptest.NewRequest("POST", "https://"+host+"/_mdoc/login", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Origin", "https://"+host)
	w := httptest.NewRecorder()
	g.ServeHTTP(w, r)
	return w
}

func TestGatewaySeparatesPublicContentPasswordsCookiesAndRateLimits(t *testing.T) {
	root := t.TempDir()
	gatewayContent(t, root, "public-id", "public.doc.raoqu.cc", "")
	gatewayContent(t, root, "private-id", "private.doc.raoqu.cc", "first-password")
	gatewayContent(t, root, "other-id", "other.doc.raoqu.cc", "second-password")
	g := NewGateway(root, DefaultDomain)
	if w := gatewayGET(g, "https://public.doc.raoqu.cc/"); w.Code != 200 || w.Body.String() != "public-id_HOME" {
		t.Fatalf("public site: %d %s", w.Code, w.Body.String())
	}
	for _, host := range []string{"private.doc.raoqu.cc", "other.doc.raoqu.cc"} {
		for _, path := range []string{"/", "/post/doc/", "/attachments/file.txt", "/index.json"} {
			if w := gatewayGET(g, "https://"+host+path); w.Code != 401 || strings.Contains(w.Body.String(), "_HOME") {
				t.Fatalf("password bypass for %s%s: %d", host, path, w.Code)
			}
		}
	}
	if w := gatewayLogin(g, "other.doc.raoqu.cc", "first-password"); w.Code != 401 {
		t.Fatal("one knowledge base accepted another's password")
	}
	login := gatewayLogin(g, "private.doc.raoqu.cc", "first-password")
	if login.Code != 303 || login.Header().Get("Location") != "/post/doc/?mode=read" || len(login.Result().Cookies()) != 1 {
		t.Fatalf("login lost deep link: %d %s", login.Code, login.Body.String())
	}
	cookie := login.Result().Cookies()[0]
	if cookie.Domain != "" || !cookie.HttpOnly || !cookie.Secure {
		t.Fatal("session cookie is not limited to its own host")
	}
	if w := gatewayGET(g, "https://private.doc.raoqu.cc/post/doc/", cookie); w.Code != 200 || w.Body.String() != "private-id_DOCUMENT" {
		t.Fatal("authenticated site unavailable")
	}
	if w := gatewayGET(g, "https://other.doc.raoqu.cc/post/doc/", cookie); w.Code != 401 {
		t.Fatal("session crossed knowledge bases")
	}
	// Even deliberately renaming the cookie cannot reuse its signature.
	otherLogin := gatewayLogin(g, "other.doc.raoqu.cc", "second-password")
	forged := *cookie
	forged.Name = otherLogin.Result().Cookies()[0].Name
	if w := gatewayGET(g, "https://other.doc.raoqu.cc/", &forged); w.Code != 401 {
		t.Fatal("renamed session crossed knowledge bases")
	}
	for i := 0; i < 5; i++ {
		gatewayLogin(g, "private.doc.raoqu.cc", "wrong-password")
	}
	if w := gatewayLogin(g, "private.doc.raoqu.cc", "first-password"); w.Code != 429 {
		t.Fatal("site rate limit was not preserved across requests")
	}
	if w := gatewayLogin(g, "other.doc.raoqu.cc", "second-password"); w.Code != 303 {
		t.Fatal("rate limit crossed knowledge bases")
	}
	for _, path := range []string{"/../private-id/public/index.html", "/%2e%2e/private-id/public/index.html", "/public.access.json", "/sites.json"} {
		w := gatewayGET(g, "https://public.doc.raoqu.cc"+path)
		if strings.Contains(w.Body.String(), "private-id_") || strings.Contains(w.Body.String(), "passwordHash") {
			t.Fatalf("sibling content exposed through %s", path)
		}
	}
}

func TestGatewayRenamesAtomicallyAndRejectsConflictingDomains(t *testing.T) {
	root := t.TempDir()
	site := gatewayContent(t, root, "stable-id", "old.doc.raoqu.cc", "")
	g := NewGateway(root, DefaultDomain)
	if gatewayGET(g, "https://old.doc.raoqu.cc/").Code != 200 {
		t.Fatal("initial route missing")
	}
	site.Host = "new.doc.raoqu.cc"
	if err := Register(root, DefaultDomain, site); err != nil {
		t.Fatal(err)
	}
	if gatewayGET(g, "https://old.doc.raoqu.cc/").Code != 404 || gatewayGET(g, "https://new.doc.raoqu.cc/").Body.String() != "stable-id_HOME" {
		t.Fatal("rename did not withdraw the old hostname immediately")
	}
	if err := Register(root, DefaultDomain, Registration{ID: "other-id", Host: site.Host}); err == nil {
		t.Fatal("conflicting hostname accepted")
	}
	if w := gatewayGET(g, "https://new.doc.raoqu.cc/"); w.Body.String() != "stable-id_HOME" {
		t.Fatal("conflict overwrote the original site")
	}
	// Switching to protected mode must hide old plaintext before rsync begins.
	site.PasswordProtected = true
	if err := Register(root, DefaultDomain, site); err != nil {
		t.Fatal(err)
	}
	if w := gatewayGET(g, "https://new.doc.raoqu.cc/"); w.Code != 503 || strings.Contains(w.Body.String(), "stable-id_HOME") {
		t.Fatal("protection transition exposed previous plaintext")
	}
	if w := gatewayGET(g, "https://new.doc.raoqu.cc/_mdoc/health"); w.Code != 200 || w.Header().Get("X-Mdoc-Site-ID") != site.ID || w.Header().Get("X-Mdoc-Site-Directory") != filepath.Join(root, site.ID, "public") {
		t.Fatal("initial deployment health probe unavailable")
	}
	if err := os.WriteFile(filepath.Join(root, "sites.json"), []byte("corrupted"), 0600); err != nil {
		t.Fatal(err)
	}
	if gatewayGET(g, "https://new.doc.raoqu.cc/").Code != 503 {
		t.Fatal("corrupt registry fell back to cached routes")
	}
}

func TestGatewayRestrictsCertificatePermissionToRegisteredDomainsAndLoopback(t *testing.T) {
	root := t.TempDir()
	gatewayContent(t, root, "public-id", "public.doc.raoqu.cc", "")
	g := NewGateway(root, DefaultDomain)
	for _, test := range []struct {
		target, peer string
		status       int
	}{
		{"http://127.0.0.1:8090/_mdoc/tls/ask?domain=public.doc.raoqu.cc", "127.0.0.1:1234", 200},
		{"http://127.0.0.1:8090/_mdoc/tls/ask?domain=unknown.doc.raoqu.cc", "127.0.0.1:1234", 403},
		{"http://127.0.0.1:8090/_mdoc/tls/ask?domain=outside.example", "127.0.0.1:1234", 403},
		{"http://127.0.0.1:8090/_mdoc/tls/ask?domain=public.doc.raoqu.cc", "192.0.2.1:1234", 404},
		{"https://public.doc.raoqu.cc/_mdoc/tls/ask?domain=public.doc.raoqu.cc", "127.0.0.1:1234", 404},
	} {
		r := httptest.NewRequest("GET", test.target, nil)
		r.RemoteAddr = test.peer
		w := httptest.NewRecorder()
		g.ServeHTTP(w, r)
		if w.Code != test.status {
			t.Fatalf("%s from %s: got %d, want %d", test.target, test.peer, w.Code, test.status)
		}
	}
	for _, host := range []string{"unknown.doc.raoqu.cc", "doc.raoqu.cc", "deep.public.doc.raoqu.cc", "public.example.test", "../public.doc.raoqu.cc"} {
		r := httptest.NewRequest("GET", "http://localhost/", nil)
		r.Host = host
		r.Header.Set("X-Forwarded-Host", "public.doc.raoqu.cc")
		w := httptest.NewRecorder()
		g.ServeHTTP(w, r)
		if w.Code != 404 {
			t.Fatalf("invalid Host accepted: %s", host)
		}
	}
}

func TestRegistrySerializesCompetingRegistrationsAndRejectsSymlinks(t *testing.T) {
	root := t.TempDir()
	var wg sync.WaitGroup
	errors := make(chan error, 2)
	for _, id := range []string{"first", "second"} {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			errors <- Register(root, DefaultDomain, Registration{ID: id, Host: "same.doc.raoqu.cc"})
		}(id)
	}
	wg.Wait()
	close(errors)
	succeeded := 0
	for err := range errors {
		if err == nil {
			succeeded++
		}
	}
	if succeeded != 1 {
		t.Fatalf("competing registrations: %d succeeded", succeeded)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(root, "linked")); err != nil {
		t.Fatal(err)
	}
	if err := Register(root, DefaultDomain, Registration{ID: "linked", Host: "linked.doc.raoqu.cc"}); err == nil {
		t.Fatal("symlink site registered")
	}
}
