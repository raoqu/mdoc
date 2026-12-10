package publishedsite

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const testPassword = "test-password-123"

func testSite(t *testing.T, basePath string) (*Handler, Credentials, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "site")
	for name, content := range map[string]string{"index.html": "PRIVATE_HOME", "post/doc/index.html": "PRIVATE_DOCUMENT", "attachments/file.txt": "PRIVATE_ATTACHMENT", "index.json": "PRIVATE_SEARCH", "index.xml": "PRIVATE_RSS", "sitemap.xml": "PRIVATE_SITEMAP"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "attachments", "file.unknownext"), []byte("PRIVATE_UNKNOWN_ATTACHMENT"), 0600); err != nil {
		t.Fatal(err)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(testPassword), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	credentials := Credentials{string(hash), base64.RawStdEncoding.EncodeToString([]byte("01234567890123456789012345678901"))}
	if err = Seal(dir, credentials); err != nil {
		t.Fatal(err)
	}
	auth := dir + ".access.json"
	data, _ := json.Marshal(credentials)
	if err = os.WriteFile(auth, data, 0600); err != nil {
		t.Fatal(err)
	}
	return NewHandler(dir, auth, basePath), credentials, dir
}

func loginRequest(h *Handler, password, next string) *httptest.ResponseRecorder {
	form := url.Values{"password": {password}, "next": {next}}
	r := httptest.NewRequest("POST", "https://docs.test"+h.basePath+"_mdoc/login", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Origin", "https://docs.test")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestPasswordGateCoversAllContentAndPreservesDeepLink(t *testing.T) {
	h, credentials, dir := testSite(t, "/docs/")
	for _, name := range []string{"", "post/doc/", "attachments/file.txt", "index.json", "index.xml", "sitemap.xml", "post/doc/index.html", "%69ndex.json"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "https://docs.test/docs/"+name, nil))
		if w.Code != 401 || !strings.Contains(w.Body.String(), "请输入访问密码") {
			t.Fatalf("%s: %d %s", name, w.Code, w.Body.String())
		}
		for _, secret := range []string{"PRIVATE_", testPassword, credentials.PasswordHash, credentials.Key} {
			if strings.Contains(w.Body.String(), secret) {
				t.Fatalf("login leaked %s", secret)
			}
		}
		if w.Header().Get("Cache-Control") != "no-store, private" {
			t.Fatal("login is cacheable")
		}
	}
	for _, name := range []string{BundleName, ".access.json"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "https://docs.test/docs/"+name, nil))
		if w.Code != 404 {
			t.Fatalf("internal file visible: %s", name)
		}
	}
	for _, entry := range []string{"index.html", BundleName} {
		data, err := os.ReadFile(filepath.Join(dir, entry))
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{"PRIVATE_", credentials.PasswordHash, credentials.Key, testPassword} {
			if strings.Contains(string(data), secret) {
				t.Fatal("public directory contains plaintext")
			}
		}
	}
	wrong := loginRequest(h, "wrong", "/docs/post/doc/?mode=read")
	if wrong.Code != 401 || len(wrong.Result().Cookies()) != 0 {
		t.Fatal("wrong password accepted")
	}
	valid := loginRequest(h, testPassword, "/docs/post/doc/?mode=read")
	if valid.Code != 303 || valid.Header().Get("Location") != "/docs/post/doc/?mode=read" {
		t.Fatalf("lost target: %d %s", valid.Code, valid.Header().Get("Location"))
	}
	cookie := valid.Result().Cookies()[0]
	if !cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteStrictMode || cookie.Path != "/docs/" || cookie.Domain != "" {
		t.Fatalf("unsafe cookie: %+v", cookie)
	}
	for target, expected := range map[string]string{"post/doc/": "PRIVATE_DOCUMENT", "attachments/file.txt": "PRIVATE_ATTACHMENT", "index.json": "PRIVATE_SEARCH", "index.xml": "PRIVATE_RSS", "sitemap.xml": "PRIVATE_SITEMAP"} {
		r := httptest.NewRequest("GET", "https://docs.test/docs/"+target, nil)
		r.AddCookie(cookie)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 200 || !strings.Contains(w.Body.String(), expected) {
			t.Fatalf("valid session denied %s: %d %s", target, w.Code, w.Body.String())
		}
		if w.Header().Get("Cache-Control") != "no-store, private" {
			t.Fatal("protected content is cacheable")
		}
	}
	rangeRequest := httptest.NewRequest("GET", "https://docs.test/docs/attachments/file.txt", nil)
	rangeRequest.AddCookie(cookie)
	rangeRequest.Header.Set("Range", "bytes=0-6")
	rangeResponse := httptest.NewRecorder()
	h.ServeHTTP(rangeResponse, rangeRequest)
	if rangeResponse.Code != http.StatusPartialContent || rangeResponse.Body.String() != "PRIVATE" {
		t.Fatalf("attachment range: %d %s", rangeResponse.Code, rangeResponse.Body.String())
	}
	unknownRequest := httptest.NewRequest("GET", "https://docs.test/docs/attachments/file.unknownext", nil)
	unknownRequest.AddCookie(cookie)
	unknownResponse := httptest.NewRecorder()
	h.ServeHTTP(unknownResponse, unknownRequest)
	if unknownResponse.Code != 200 || unknownResponse.Body.String() != "PRIVATE_UNKNOWN_ATTACHMENT" {
		t.Fatalf("attachment sniff: %d %s", unknownResponse.Code, unknownResponse.Body.String())
	}
	logout := httptest.NewRequest("POST", "https://docs.test/docs/_mdoc/logout", nil)
	logout.AddCookie(cookie)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, logout)
	if w.Code != 303 || w.Result().Cookies()[0].MaxAge != -1 {
		t.Fatal("logout did not clear cookie")
	}
}

func TestRedirectsSessionsAndLoginRequestSafety(t *testing.T) {
	h, credentials, _ := testSite(t, "/docs/")
	for _, target := range []string{"https://evil.test/", "//evil.test/docs/", "/elsewhere/", "/docs/../../escape", "/docs/%2e%2e/escape", "/docs/%5cevil", "/docs/_mdoc/login", "/docs/%0d%0aLocation:evil"} {
		if got := h.safeTarget(target); got != "/docs/" {
			t.Fatalf("unsafe redirect accepted: %s -> %s", target, got)
		}
	}
	for _, origin := range []string{"https://evil.test", "null"} {
		r := httptest.NewRequest("POST", "https://docs.test/docs/_mdoc/login", strings.NewReader("password="+testPassword))
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 403 {
			t.Fatal("cross-origin login accepted")
		}
	}
	for _, value := range []string{"forged", strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10) + ".forged"} {
		r := httptest.NewRequest("GET", "https://docs.test/docs/post/doc/", nil)
		r.AddCookie(&http.Cookie{Name: h.cookieName, Value: value})
		if h.authorized(r, credentials) {
			t.Fatal("forged cookie accepted")
		}
	}
	expired := strconv.FormatInt(time.Now().Add(-time.Second).Unix(), 10)
	r := httptest.NewRequest("GET", "https://docs.test/docs/", nil)
	r.AddCookie(&http.Cookie{Name: h.cookieName, Value: expired + "." + h.signature(credentials, expired)})
	if h.authorized(r, credentials) {
		t.Fatal("expired session accepted")
	}
	cookie := loginRequest(h, testPassword, "/docs/").Result().Cookies()[0]
	r = httptest.NewRequest("GET", "https://docs.test/docs/", nil)
	r.AddCookie(cookie)
	rotated := credentials
	rotated.PasswordHash += "changed"
	if h.authorized(r, rotated) {
		t.Fatal("old session survived password change")
	}
	other := NewHandler(h.directory, h.authFile, "/another/")
	r.AddCookie(&http.Cookie{Name: other.cookieName, Value: cookie.Value})
	if other.authorized(r, credentials) {
		t.Fatal("session accepted by another site")
	}
}

func TestLoginRateLimitAndFailClosedReload(t *testing.T) {
	h, _, dir := testSite(t, "/")
	for i := 0; i < 5; i++ {
		if w := loginRequest(h, "bad", "/"); w.Code != 401 {
			t.Fatalf("attempt %d: %d", i, w.Code)
		}
	}
	if w := loginRequest(h, testPassword, "/"); w.Code != 429 || w.Header().Get("Retry-After") == "" {
		t.Fatal("password guessing was not limited")
	}
	// Changing a spoofed forwarding header on a direct connection cannot help.
	r := httptest.NewRequest("POST", "https://docs.test/_mdoc/login", strings.NewReader("password="+testPassword))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("X-Forwarded-For", "1.2.3.4")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 429 {
		t.Fatal("spoofed forwarding header bypassed throttle")
	}
	if _, err := h.load(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(h.authFile); err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "https://docs.test/", nil))
	if w.Code != 503 || strings.Contains(w.Body.String(), "PRIVATE_") {
		t.Fatal("missing key fell back to cached content")
	}
	// Even a plain static host sees no documents without the private key.
	w = httptest.NewRecorder()
	http.FileServer(http.Dir(dir)).ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	if strings.Contains(w.Body.String(), "PRIVATE_") {
		t.Fatal("static fallback exposed documents")
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "https://docs.test/_mdoc/health", nil))
	if w.Code != 200 || w.Header().Get("X-Mdoc-Site-Protocol") != "1" {
		t.Fatal("gateway setup probe unavailable")
	}
}

func TestCredentialValidationAndBundleAuthentication(t *testing.T) {
	for _, password := range []string{"short", strings.Repeat("密", 25)} {
		if _, err := NewCredentials(password); err == nil {
			t.Fatal("invalid password accepted")
		}
	}
	credentials, err := NewCredentials(testPassword)
	if err != nil {
		t.Fatal(err)
	}
	if credentials.Validate() != nil || bcrypt.CompareHashAndPassword([]byte(credentials.PasswordHash), []byte(testPassword)) != nil {
		t.Fatal("password hash invalid")
	}
	h, _, dir := testSite(t, "/")
	data, err := os.ReadFile(filepath.Join(dir, BundleName))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = openBundle(data, credentials); err == nil {
		t.Fatal("wrong encryption key accepted")
	}
	if _, err = h.load(); err != nil {
		t.Fatal(err)
	}
	data[len(data)-1] ^= 1
	if err = os.WriteFile(filepath.Join(dir, BundleName), data, 0600); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "https://docs.test/", nil))
	if w.Code != 503 {
		t.Fatal("tampered bundle accepted or cached content reused")
	}
}

func TestDisablingProtectionRestoresPlainPublication(t *testing.T) {
	h, _, dir := testSite(t, "/docs/")
	if _, err := h.load(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, BundleName)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("NOW_PUBLIC"), 0600); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "https://docs.test/docs/", nil))
	if w.Code != 503 {
		t.Fatal("incomplete deployment exposed plaintext")
	}
	if err := os.Remove(h.authFile); err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "https://docs.test/docs/", nil))
	if w.Code != 200 || w.Body.String() != "NOW_PUBLIC" {
		t.Fatal("disabled protection did not restore public site")
	}
	if w.Header().Get("X-Robots-Tag") != "" || w.Header().Get("Cache-Control") != "" {
		t.Fatal("public site retained protected indexing/cache policy")
	}
}
