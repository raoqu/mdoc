package publishedsite

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/gofrs/flock"
)

const DefaultDomain = "doc.raoqu.cc"
const DefaultRoot = "/www/wwwroot/mdoc-sites"

var siteLabel = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

func ValidSiteLabel(label string) bool { return siteLabel.MatchString(label) }

type Registration struct {
	ID                string `json:"id"`
	Host              string `json:"host"`
	PasswordProtected bool   `json:"passwordProtected"`
}

type registry map[string]Registration

func (s Registration) validate(domain string) error {
	label := strings.TrimSuffix(s.Host, "."+domain)
	if !ValidSiteLabel(s.ID) || !ValidSiteLabel(label) || s.Host != label+"."+domain {
		return errors.New("无效站点 ID 或子域名")
	}
	return nil
}

func readRegistry(root, domain string) (registry, error) {
	data, err := os.ReadFile(filepath.Join(root, "sites.json"))
	if os.IsNotExist(err) {
		return registry{}, nil
	}
	if err != nil {
		return nil, err
	}
	var sites registry
	if err = json.Unmarshal(data, &sites); err != nil {
		return nil, err
	}
	if sites == nil {
		return nil, errors.New("站点注册表为空")
	}
	hosts := map[string]bool{}
	for id, site := range sites {
		if id != site.ID || site.validate(domain) != nil || hosts[site.Host] {
			return nil, errors.New("站点注册表包含无效或重复的域名")
		}
		hosts[site.Host] = true
	}
	return sites, nil
}

// Registry and credentials live outside every site's public directory. Updating
// one ID atomically also withdraws its previous hostname, without a Caddy reload.
func Register(root, domain string, site Registration) error {
	if err := site.validate(domain); err != nil {
		return err
	}
	if err := os.MkdirAll(root, 0755); err != nil {
		return err
	}
	lock := flock.New(filepath.Join(root, ".registry.lock"))
	if err := lock.Lock(); err != nil {
		return err
	}
	defer lock.Unlock()
	sites, err := readRegistry(root, domain)
	if err != nil {
		return err
	}
	for id, other := range sites {
		if id != site.ID && other.Host == site.Host {
			return fmt.Errorf("子域名 %s 已被其他知识库使用", site.Host)
		}
	}
	if err = checkSiteDirectory(root, site.ID); err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Join(root, site.ID, "public"), 0755); err != nil {
		return err
	}
	sites[site.ID] = site
	data, err := json.MarshalIndent(sites, "", "  ")
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(root, ".sites-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err = file.Write(data); err != nil {
		file.Close()
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), filepath.Join(root, "sites.json"))
}

func checkSiteDirectory(root, id string) error {
	for _, dir := range []string{filepath.Join(root, id), filepath.Join(root, id, "public")} {
		info, err := os.Lstat(dir)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return errors.New("站点目录必须是真实目录，不能使用符号链接")
		}
	}
	return nil
}

type gatewaySite struct {
	registration Registration
	handler      *Handler
}

type Gateway struct {
	root, domain string
	mu           sync.Mutex
	info         os.FileInfo
	sites        map[string]gatewaySite
}

func NewGateway(root, domain string) *Gateway {
	return &Gateway{root: filepath.Clean(root), domain: strings.ToLower(domain)}
}

// Stat the atomically replaced registry on each request so renames and access
// changes take effect immediately. Existing handlers retain their own cache and
// rate limiter; no unregistered Host can create a handler or obtain a certificate.
func (g *Gateway) site(host string) (gatewaySite, bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	info, err := os.Stat(filepath.Join(g.root, "sites.json"))
	if os.IsNotExist(err) {
		g.info, g.sites = nil, nil
		return gatewaySite{}, false, nil
	}
	if err != nil {
		return gatewaySite{}, false, err
	}
	if g.info == nil || !os.SameFile(g.info, info) || g.info.ModTime() != info.ModTime() || g.info.Size() != info.Size() {
		registrations, readErr := readRegistry(g.root, g.domain)
		if readErr != nil {
			return gatewaySite{}, false, readErr
		}
		next := make(map[string]gatewaySite, len(registrations))
		for _, registration := range registrations {
			previous := g.sites[registration.Host]
			if previous.registration != registration {
				dir := filepath.Join(g.root, registration.ID, "public")
				previous = gatewaySite{registration, NewHandler(dir, dir+".access.json", "/")}
				previous.handler.requirePassword = registration.PasswordProtected
			}
			next[registration.Host] = previous
		}
		g.info, g.sites = info, next
	}
	site, ok := g.sites[host]
	return site, ok, nil
}

func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/_mdoc/tls/ask" {
		// A public request also arrives from the local Caddy; require its local
		// destination Host as well, so the wildcard proxy cannot expose this API.
		peer, _, _ := net.SplitHostPort(r.RemoteAddr)
		host, _, _ := net.SplitHostPort(r.Host)
		if host == "" {
			host = r.Host
		}
		if r.Method != http.MethodGet || net.ParseIP(peer) == nil || !net.ParseIP(peer).IsLoopback() || (host != "127.0.0.1" && host != "localhost" && host != "::1") {
			http.NotFound(w, r)
			return
		}
		_, ok, err := g.site(r.URL.Query().Get("domain"))
		if err != nil || !ok {
			http.Error(w, "domain not registered", http.StatusForbidden)
			return
		}
		w.WriteHeader(http.StatusOK)
		return
	}
	host := r.Host
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if err := (Registration{ID: "check", Host: host}).validate(g.domain); err != nil {
		http.NotFound(w, r)
		return
	}
	site, ok, err := g.site(host)
	if err != nil {
		http.Error(w, "站点配置暂不可用", http.StatusServiceUnavailable)
		return
	}
	if !ok {
		http.NotFound(w, r)
		return
	}
	if err = checkSiteDirectory(g.root, site.registration.ID); err != nil {
		http.Error(w, "站点目录暂不可用", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("X-Mdoc-Site-ID", site.registration.ID)
	if r.URL.Path == "/_mdoc/health" {
		w.Header().Set("X-Mdoc-Site-Directory", filepath.Join(g.root, site.registration.ID, "public"))
	}
	site.handler.ServeHTTP(w, r)
}
