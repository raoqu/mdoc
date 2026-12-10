package publishedsite

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

type snapshot struct {
	bundleInfo, authInfo os.FileInfo
	credentials          Credentials
	files                http.Handler
}

type attempt struct {
	count int
	until time.Time
}

type Handler struct {
	directory, authFile, basePath, cookieName string
	requirePassword                           bool
	mu                                        sync.Mutex
	cached                                    *snapshot
	attempts                                  map[string]attempt
	checking                                  chan struct{}
}

func NewHandler(directory, authFile, basePath string) *Handler {
	basePath = "/" + strings.Trim(basePath, "/")
	if basePath != "/" {
		basePath += "/"
	}
	sum := sha256.Sum256([]byte(basePath + "\x00" + directory))
	return &Handler{directory: directory, authFile: authFile, basePath: basePath, cookieName: fmt.Sprintf("mdoc_session_%x", sum[:6]), attempts: make(map[string]attempt), checking: make(chan struct{}, 4)}
}

// Reload when either deployment file changes. A key/bundle mismatch fails closed
// during deployment; previous decrypted content is never used as a fallback.
func (h *Handler) load() (*snapshot, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	bundleInfo, err := os.Stat(filepath.Join(h.directory, BundleName))
	if os.IsNotExist(err) {
		h.cached = nil
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	authInfo, err := os.Stat(h.authFile)
	if err != nil {
		return nil, err
	}
	if c := h.cached; c != nil && os.SameFile(c.bundleInfo, bundleInfo) && c.bundleInfo.ModTime() == bundleInfo.ModTime() && c.bundleInfo.Size() == bundleInfo.Size() && os.SameFile(c.authInfo, authInfo) && c.authInfo.ModTime() == authInfo.ModTime() && c.authInfo.Size() == authInfo.Size() {
		return c, nil
	}
	auth, err := os.ReadFile(h.authFile)
	if err != nil {
		return nil, err
	}
	var credentials Credentials
	if err = json.Unmarshal(auth, &credentials); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(h.directory, BundleName))
	if err != nil {
		return nil, err
	}
	archive, err := openBundle(data, credentials)
	if err != nil {
		return nil, err
	}
	h.cached = &snapshot{bundleInfo, authInfo, credentials, http.FileServer(http.FS(noListingFS{archive}))}
	return h.cached, nil
}

type noListingFS struct{ fs.FS }

func (f noListingFS) Open(name string) (fs.File, error) {
	file, err := f.FS.Open(name)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, err
	}
	if info.IsDir() {
		index, indexErr := f.FS.Open(path.Join(name, "index.html"))
		if indexErr != nil {
			file.Close()
			return nil, fs.ErrNotExist
		}
		index.Close()
		return file, nil
	}
	// ZIP entries cannot seek. HTTP content sniffing and Range requests require
	// seeking, including audio/video playback and downloads with unknown suffixes.
	data, err := io.ReadAll(file)
	file.Close()
	if err != nil {
		return nil, err
	}
	return &seekFile{bytes.NewReader(data), info}, nil
}

type seekFile struct {
	*bytes.Reader
	info fs.FileInfo
}

func (f *seekFile) Stat() (fs.FileInfo, error) { return f.info, nil }
func (f *seekFile) Close() error               { return nil }

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store, private")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "same-origin")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow, noarchive")
	if !strings.HasPrefix(r.URL.Path, h.basePath) {
		http.NotFound(w, r)
		return
	}
	relative := strings.TrimPrefix(r.URL.Path, h.basePath)
	if relative == "_mdoc/health" {
		w.Header().Set("X-Mdoc-Site-Protocol", "1")
		w.Header().Set("X-Mdoc-Site-Base-Path", h.basePath)
		w.Write([]byte("ok"))
		return
	}
	if relative == BundleName || strings.HasPrefix(relative, ".") {
		http.NotFound(w, r)
		return
	}
	site, err := h.load()
	if err != nil {
		http.Error(w, "受保护站点暂不可用，请联系管理员", http.StatusServiceUnavailable)
		return
	}
	if site == nil {
		// An existing secret means this is a protected deployment in progress.
		if _, err := os.Stat(h.authFile); h.requirePassword || !os.IsNotExist(err) {
			http.Error(w, "受保护站点暂不可用，请联系管理员", 503)
			return
		}
		w.Header().Del("Cache-Control")
		w.Header().Del("X-Robots-Tag")
		http.StripPrefix(strings.TrimSuffix(h.basePath, "/"), http.FileServer(http.Dir(h.directory))).ServeHTTP(w, r)
		return
	}
	if relative == "_mdoc/login" {
		h.login(w, r, site)
		return
	}
	if relative == "_mdoc/logout" {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", 405)
			return
		}
		if !sameOrigin(r) {
			http.Error(w, "请求来源无效", 403)
			return
		}
		h.setCookie(w, "", -1)
		http.Redirect(w, r, h.basePath, http.StatusSeeOther)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", 405)
		return
	}
	if !h.authorized(r, site.credentials) {
		h.form(w, http.StatusUnauthorized, r.URL.RequestURI(), "")
		return
	}
	http.StripPrefix(strings.TrimSuffix(h.basePath, "/"), site.files).ServeHTTP(w, r)
}

func sameOrigin(r *http.Request) bool {
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		u, err := url.Parse(origin)
		return err == nil && u.Host == r.Host && (u.Scheme == "https" || u.Scheme == "http")
	}
	return true
}

func (h *Handler) safeTarget(target string) string {
	u, err := url.ParseRequestURI(target)
	if err != nil || u.IsAbs() || u.Host != "" || !strings.HasPrefix(u.Path, h.basePath) || strings.HasPrefix(u.Path, "//") || strings.ContainsAny(u.Path, "\\\r\n") || !strings.HasPrefix(path.Clean(u.Path)+"/", h.basePath) || strings.HasPrefix(strings.TrimPrefix(u.Path, h.basePath), "_mdoc/") {
		return h.basePath
	}
	return u.RequestURI()
}

func (h *Handler) signature(credentials Credentials, value string) string {
	mac := hmac.New(sha256.New, []byte(credentials.Key+"\x00"+credentials.PasswordHash))
	mac.Write([]byte(h.cookieName + "\x00" + value))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (h *Handler) authorized(r *http.Request, credentials Credentials) bool {
	cookie, err := r.Cookie(h.cookieName)
	if err != nil {
		return false
	}
	parts := strings.Split(cookie.Value, ".")
	if len(parts) != 2 {
		return false
	}
	expires, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || expires <= time.Now().Unix() || expires > time.Now().Add(12*time.Hour).Unix() {
		return false
	}
	return hmac.Equal([]byte(parts[1]), []byte(h.signature(credentials, parts[0])))
}

func (h *Handler) setCookie(w http.ResponseWriter, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: h.cookieName, Value: value, Path: h.basePath, HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode, MaxAge: maxAge})
}

// Trust forwarding headers only from the local reverse proxy. Caddy appends the
// actual client IP last, so user-supplied leading values cannot evade throttling.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		forwarded := strings.Split(r.Header.Get("X-Forwarded-For"), ",")
		if ip := net.ParseIP(strings.TrimSpace(forwarded[len(forwarded)-1])); ip != nil {
			return ip.String()
		}
	}
	return host
}

func (h *Handler) reserveAttempt(ip string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now()
	for key, entry := range h.attempts {
		if !now.Before(entry.until) {
			delete(h.attempts, key)
		}
	}
	entry := h.attempts[ip]
	if entry.count >= 5 || (entry.count == 0 && len(h.attempts) >= 2048) {
		return false
	}
	if entry.count == 0 {
		entry.until = now.Add(time.Minute)
	}
	entry.count++
	h.attempts[ip] = entry
	return true
}

func (h *Handler) login(w http.ResponseWriter, r *http.Request, site *snapshot) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", 405)
		return
	}
	if !sameOrigin(r) {
		http.Error(w, "请求来源无效", 403)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "无效登录请求", 400)
		return
	}
	target := h.safeTarget(r.PostForm.Get("next"))
	if !h.reserveAttempt(clientIP(r)) {
		w.Header().Set("Retry-After", "60")
		h.form(w, 429, target, "尝试次数过多，请稍后重试")
		return
	}
	select {
	case h.checking <- struct{}{}:
		defer func() { <-h.checking }()
	default:
		http.Error(w, "请稍后重试", 429)
		return
	}
	password := r.PostForm.Get("password")
	if len(password) > 72 || bcrypt.CompareHashAndPassword([]byte(site.credentials.PasswordHash), []byte(password)) != nil {
		h.form(w, 401, target, "密码错误，请重试")
		return
	}
	expires := strconv.FormatInt(time.Now().Add(12*time.Hour).Unix(), 10)
	h.setCookie(w, expires+"."+h.signature(site.credentials, expires), 12*60*60)
	http.Redirect(w, r, target, http.StatusSeeOther)
}

var loginTemplate = template.Must(template.New("login").Parse(`<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>密码访问 · Mdoc</title>
<style>body{margin:0;min-height:100vh;display:grid;place-items:center;background:#f5f5f0;color:#24332a;font:16px system-ui,sans-serif}main{box-sizing:border-box;width:min(420px,90vw);padding:36px;background:white;border:1px solid #dde3dc;border-radius:16px}h1{font-size:24px;margin-top:0}p{color:#65736a;line-height:1.6}label{display:block;margin:24px 0 8px}input,button{box-sizing:border-box;width:100%;padding:12px;border-radius:8px;font:inherit}input{border:1px solid #bfcbbf}button{border:0;background:#42694f;color:white;margin-top:18px;cursor:pointer}.error{color:#b42318}</style></head>
<body><main><h1>请输入访问密码</h1><p>此知识库已启用密码保护，验证后即可阅读文档。</p><form method="post" action="{{.Action}}"><input type="hidden" name="next" value="{{.Next}}"><label for="password">访问密码</label><input id="password" name="password" type="password" autocomplete="current-password" required autofocus maxlength="72">{{if .Error}}<p class="error" role="alert">{{.Error}}</p>{{end}}<button type="submit">验证并进入</button></form></main></body></html>`))

func (h *Handler) form(w http.ResponseWriter, status int, target, message string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	w.WriteHeader(status)
	_ = loginTemplate.Execute(w, struct{ Action, Next, Error string }{h.basePath + "_mdoc/login", h.safeTarget(target), message})
}
