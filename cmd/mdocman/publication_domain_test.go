package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"mdocman/internal/publishedsite"
)

func TestPublicationGatewayChecksKnowledgeBaseIdentityAndRemoteDirectory(t *testing.T) {
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Mdoc-Site-Protocol", "1")
		w.Header().Set("X-Mdoc-Site-Base-Path", "/")
		w.Header().Set("X-Mdoc-Site-ID", "actual-id")
		w.Header().Set("X-Mdoc-Site-Directory", "/srv/sites/actual-id/public")
	}))
	defer remote.Close()
	for _, test := range []struct {
		id, directory string
		ok            bool
	}{
		{"actual-id", "/srv/sites/actual-id/public", true},
		{"other-id", "/srv/sites/actual-id/public", false},
		{"actual-id", "/different/root/actual-id/public", false},
	} {
		err := checkPublicationSiteGateway(context.Background(), remote.URL, test.id, test.directory)
		if (err == nil) != test.ok {
			t.Fatalf("identity/directory check: %v", err)
		}
	}
}

func TestPublicationSubdomainDefaultsAreRandomStableAndConcurrent(t *testing.T) {
	root := filepath.Join(t.TempDir(), "first")
	var wg sync.WaitGroup
	configs := make(chan publicationConfig, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			config, err := readPublicationConfig(root)
			if err != nil {
				t.Error(err)
				return
			}
			configs <- config
		}()
	}
	wg.Wait()
	close(configs)
	var first publicationConfig
	for config := range configs {
		if first.SiteID == "" {
			first = config
		}
		if config.SiteID != first.SiteID || config.Subdomain != first.Subdomain || config.BaseURL != first.BaseURL || config.DeployTarget != first.DeployTarget {
			t.Fatal("concurrent readers changed the generated identity")
		}
	}
	if !publishedsite.ValidSiteLabel(first.SiteID) || first.Subdomain != first.SiteID || first.BaseURL != publicationSiteURL(first.Subdomain) || validatePublicationConfig(first) != nil {
		t.Fatalf("invalid generated config: %+v", first)
	}
	second, err := readPublicationConfig(filepath.Join(t.TempDir(), "second"))
	if err != nil {
		t.Fatal(err)
	}
	if first.SiteID == second.SiteID || first.Subdomain == second.Subdomain || first.DeployTarget == second.DeployTarget {
		t.Fatal("knowledge bases share generated identity, domain or directory")
	}
}

func TestPublicationLegacyDomainMigrationPreservesPasswordsAndCustomURLs(t *testing.T) {
	config, err := decodePublicationConfig([]byte(`{"passwordProtected":true,"accessPassword":"migration-password"}`), defaultPublicationConfig())
	if err != nil {
		t.Fatal(err)
	}
	config.BaseURL, config.DeployTarget = "https://mdoc.raoqu.cc/", "deploy@old-server:/www/wwwroot/mdoc/"
	config.SiteID, config.Subdomain = "", ""
	root := t.TempDir()
	if err = writePublicationJSON(filepath.Join(root, "config.json"), config); err != nil {
		t.Fatal(err)
	}
	migrated, err := readPublicationConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	if migrated.AccessKey != config.AccessKey || migrated.AccessPasswordHash != config.AccessPasswordHash || !migrated.PasswordProtected || migrated.Subdomain == "" || migrated.BaseURL != publicationSiteURL(migrated.Subdomain) || migrated.DeployTarget != publicationSiteTarget("deploy@old-server", migrated.SiteID) {
		t.Fatal("migration lost password state, server or domain isolation")
	}
	again, err := readPublicationConfig(root)
	if err != nil || again != migrated {
		t.Fatal("migration was not persisted")
	}
	config.BaseURL = "https://custom.example.test/docs/"
	config.DeployTarget = "deploy@old-server:/var/www/custom/"
	customRoot := t.TempDir()
	if err = writePublicationJSON(filepath.Join(customRoot, "config.json"), config); err != nil {
		t.Fatal(err)
	}
	custom, err := readPublicationConfig(customRoot)
	if err != nil || custom.Subdomain != "" || custom.BaseURL != config.BaseURL || custom.DeployTarget != config.DeployTarget || custom.AccessKey != config.AccessKey {
		t.Fatal("custom publication was unexpectedly migrated")
	}
}

func TestPublicationSubdomainEditsPreserveIdentityDirectoryAndPassword(t *testing.T) {
	previous, err := decodePublicationConfig([]byte(`{"passwordProtected":true,"accessPassword":"independent-password"}`), defaultPublicationConfig())
	if err != nil {
		t.Fatal(err)
	}
	next, err := decodePublicationConfig([]byte(`{"subdomain":" PUBLIC ","siteID":"forged","accessPassword":""}`), previous)
	if err != nil {
		t.Fatal(err)
	}
	if next.Subdomain != "public" || next.BaseURL != "https://public.doc.raoqu.cc/" || next.SiteID != previous.SiteID || next.DeployTarget != previous.DeployTarget || next.AccessKey != previous.AccessKey || next.AccessPasswordHash != previous.AccessPasswordHash || !next.PasswordProtected {
		t.Fatal("domain edit changed identity, directory or credentials")
	}
	for _, subdomain := range []string{"bad.name", "-bad", "bad-", "bad_name", "中文", strings.Repeat("x", 64)} {
		input, _ := json.Marshal(map[string]string{"subdomain": subdomain})
		if _, err = decodePublicationConfig(input, previous); err == nil {
			t.Fatalf("invalid subdomain accepted: %s", subdomain)
		}
	}
	for _, baseURL := range []string{"http://public.doc.raoqu.cc/", "https://public.doc.raoqu.cc/docs/", "https://public.doc.raoqu.cc:443/", "https://deep.public.doc.raoqu.cc/", "https://.doc.raoqu.cc/"} {
		input, _ := json.Marshal(map[string]string{"baseURL": baseURL})
		if _, err = decodePublicationConfig(input, previous); err == nil {
			t.Fatalf("invalid managed URL accepted: %s", baseURL)
		}
	}
	external, err := decodePublicationConfig([]byte(`{"subdomain":"","baseURL":"https://custom.example.test/","deployTarget":"root@server:/var/www/custom/"}`), previous)
	if err != nil || external.Subdomain != "" {
		t.Fatalf("custom URL rejected: %v", err)
	}
}

func TestPublicationSubdomainAndPasswordRemainIndependentAcrossKnowledgeBases(t *testing.T) {
	s, closeServer := chatToolTestServer(t)
	defer closeServer()
	put := func(payload string) publicationConfig {
		t.Helper()
		w := httptest.NewRecorder()
		s.publicationSettings(w, httptest.NewRequest("PUT", "/api/publication", strings.NewReader(payload)))
		if w.Code != 200 {
			t.Fatal(w.Body.String())
		}
		_, root, err := s.publicationScope()
		if err != nil {
			t.Fatal(err)
		}
		config, err := readPublicationConfig(root)
		if err != nil {
			t.Fatal(err)
		}
		return config
	}
	firstDB := s.db
	first := put(`{"subdomain":"private","passwordProtected":true,"accessPassword":"first-base-password"}`)
	other, err := openDBAt(filepath.Join(t.TempDir(), "other.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	s.db = other
	second := put(`{"subdomain":"public","passwordProtected":false}`)
	if first.SiteID == second.SiteID || first.DeployTarget == second.DeployTarget || second.PasswordProtected || second.AccessKey != "" {
		t.Fatal("public and protected knowledge bases share settings")
	}
	s.db = firstDB
	_, root, err := s.publicationScope()
	if err != nil {
		t.Fatal(err)
	}
	again, err := readPublicationConfig(root)
	if err != nil || again != first {
		t.Fatal("second knowledge base changed the first's domain or password")
	}
	if info, err := os.Stat(filepath.Join(root, "config.json")); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("private configuration permissions changed")
	}
}
