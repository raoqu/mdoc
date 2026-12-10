package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mdocman/internal/publishedsite"
)

func TestPublicationPasswordSettingsRedactAndPreserveCredentials(t *testing.T) {
	s, cleanup := chatToolTestServer(t)
	defer cleanup()
	put := func(payload string, status int) string {
		t.Helper()
		w := httptest.NewRecorder()
		s.publicationSettings(w, httptest.NewRequest("PUT", "/api/publication", strings.NewReader(payload)))
		if w.Code != status {
			t.Fatalf("save: %d %s", w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	put(`{"passwordProtected":true}`, 400)
	put(`{"passwordProtected":true,"accessPassword":"short"}`, 400)
	put(`{"passwordProtected":true,"accessPassword":"a-valid-password","baseURL":"http://example.test/"}`, 400)
	response := put(`{"passwordProtected":true,"accessPassword":"a-valid-password"}`, 200)
	_, root, err := s.publicationScope()
	if err != nil {
		t.Fatal(err)
	}
	first, err := readPublicationConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	if !first.PasswordProtected || first.credentials().Validate() != nil {
		t.Fatal("password not saved")
	}
	for _, secret := range []string{"a-valid-password", first.AccessPasswordHash, first.AccessKey, "accessPasswordHash", "accessKey"} {
		if strings.Contains(response, secret) {
			t.Fatalf("settings response leaked %s", secret)
		}
	}
	if !strings.Contains(response, `"passwordConfigured":true`) {
		t.Fatal("missing configured state")
	}
	configBytes, err := os.ReadFile(filepath.Join(root, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(configBytes), "a-valid-password") {
		t.Fatal("plaintext password persisted")
	}
	response = put(`{"title":"New title","accessPassword":"","accessPasswordHash":"forged","accessKey":"forged"}`, 200)
	second, err := readPublicationConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	if second.AccessPasswordHash != first.AccessPasswordHash || second.AccessKey != first.AccessKey || second.Title != "New title" {
		t.Fatal("ordinary settings save replaced credentials")
	}
	w := httptest.NewRecorder()
	s.publicationSettings(w, httptest.NewRequest("GET", "/api/publication", nil))
	if strings.Contains(w.Body.String(), first.AccessKey) || strings.Contains(w.Body.String(), first.AccessPasswordHash) || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("GET exposed credentials or was cacheable")
	}
	var cli strings.Builder
	if err = runPublicationCLI(s, []string{"config"}, &cli); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(cli.String(), first.AccessKey) || strings.Contains(cli.String(), first.AccessPasswordHash) {
		t.Fatal("CLI exposed credentials")
	}
	put(`{"accessPassword":"replacement-password"}`, 200)
	third, err := readPublicationConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	if third.AccessKey == first.AccessKey || third.AccessPasswordHash == first.AccessPasswordHash {
		t.Fatal("password change did not rotate key and hash")
	}
	put(`{"passwordProtected":false}`, 200)
	last, err := readPublicationConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	if last.AccessKey != "" || last.AccessPasswordHash != "" || last.PasswordProtected {
		t.Fatal("password access not disabled")
	}
	put(`{"passwordProtected":true}`, 400)
}

func TestProtectedPublicationBuildSeparatesPreviewAndSealsAllPublicFiles(t *testing.T) {
	s, cleanup := chatToolTestServer(t)
	defer cleanup()
	putChatToolDocument(t, s, "public", "Example", "---\npublish: true\n---\nPROTECTED_DOCUMENT_SENTINEL", false)
	config, err := decodePublicationConfig([]byte(`{"theme":"default","baseURL":"https://example.test/docs/","passwordProtected":true,"accessPassword":"a-valid-password"}`), defaultPublicationConfig())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(t.TempDir(), "publication")
	result, err := s.runPublication(context.Background(), root, config, false)
	if err != nil {
		t.Fatal(err)
	}
	public := readPublicationTree(t, result.Output)
	for _, secret := range []string{"PROTECTED_DOCUMENT_SENTINEL", "a-valid-password", config.AccessKey, config.AccessPasswordHash} {
		if strings.Contains(public, secret) {
			t.Fatal("protected output contains plaintext or credentials")
		}
	}
	if !strings.Contains(readPublicationTree(t, filepath.Join(root, "current", "preview")), "PROTECTED_DOCUMENT_SENTINEL") {
		t.Fatal("local preview was lost")
	}
	manifest, err := os.ReadFile(filepath.Join(root, "current", "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(manifest), config.AccessKey) || strings.Contains(string(manifest), config.AccessPasswordHash) {
		t.Fatal("manifest exposed credentials")
	}
	credentials, err := os.ReadFile(filepath.Join(root, "current", "access.json"))
	if err != nil {
		t.Fatal(err)
	}
	var parsed publishedsite.Credentials
	if json.Unmarshal(credentials, &parsed) != nil || parsed.Key != config.AccessKey {
		t.Fatal("private access file missing")
	}
	h := publishedsite.NewHandler(result.Output, filepath.Join(root, "current", "access.json"), "/docs/")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "https://example.test/docs/", nil))
	if w.Code != 401 {
		t.Fatal("published output bypassed password gate")
	}
}

func TestProtectedPublicationGatewayRequiresExactProtocolAndMount(t *testing.T) {
	for _, test := range []struct {
		protocol, mount, redirect string
		ok                        bool
	}{
		{"", "", "", false}, {"1", "/", "", false}, {"1", "/docs/", "", true}, {"1", "/docs/", "/elsewhere/", false},
	} {
		t.Run(test.protocol+test.mount+test.redirect, func(t *testing.T) {
			remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/docs/_mdoc/health" {
					t.Errorf("wrong probe: %s", r.URL.Path)
				}
				w.Header().Set("X-Mdoc-Site-Protocol", test.protocol)
				w.Header().Set("X-Mdoc-Site-Base-Path", test.mount)
				if test.redirect != "" {
					http.Redirect(w, r, test.redirect, 302)
				}
			}))
			defer remote.Close()
			err := checkPublicationGateway(context.Background(), remote.URL+"/docs/")
			if (err == nil) != test.ok {
				t.Fatalf("gateway check: %v", err)
			}
		})
	}
}

func TestProtectedDeployRejectsStaticGatewayBeforeUploading(t *testing.T) {
	s, cleanup := chatToolTestServer(t)
	defer cleanup()
	remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("static")) }))
	defer remote.Close()
	config, err := decodePublicationConfig([]byte(`{"theme":"default","passwordProtected":true,"accessPassword":"a-valid-password"}`), defaultPublicationConfig())
	if err != nil {
		t.Fatal(err)
	}
	config.BaseURL = remote.URL + "/"
	// The self-signed certificate also fails the public HTTPS gateway check.
	root := filepath.Join(t.TempDir(), "not-created")
	_, err = s.runPublication(context.Background(), root, config, true)
	if err == nil || !strings.Contains(err.Error(), "未上传文档") {
		t.Fatalf("plain static deployment accepted: %v", err)
	}
	if _, err = os.Stat(root); !os.IsNotExist(err) {
		t.Fatal("deployment started before gateway check")
	}
}

func TestPublicationAccessTransfersSecretsOverStdinOutsideWebRoot(t *testing.T) {
	root := t.TempDir()
	remoteDir := filepath.Join(root, "www", "notes", "site")
	if err := os.MkdirAll(filepath.Dir(remoteDir), 0700); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(root, "bin")
	if err := os.MkdirAll(bin, 0700); err != nil {
		t.Fatal(err)
	}
	// Execute exactly the remote script passed to SSH, while recording arguments.
	if err := os.WriteFile(filepath.Join(bin, "ssh"), []byte("#!/bin/sh\nfor argument do\n  printf '%s\\n' \"$argument\" >> \"$MDOC_TEST_SSH_ARGS\"\n  script=$argument\ndone\nexec sh -c \"$script\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	arguments := filepath.Join(root, "ssh-arguments")
	t.Setenv("MDOC_TEST_SSH_ARGS", arguments)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	credentials := publishedsite.Credentials{PasswordHash: "SERVER_ONLY_HASH", Key: "SERVER_ONLY_KEY"}
	if err := writePublicationJSON(filepath.Join(root, "current", "access.json"), credentials); err != nil {
		t.Fatal(err)
	}
	config := defaultPublicationConfig()
	config.PasswordProtected = true
	config.DeployTarget = "deploy@example.test:" + remoteDir + "/"
	if _, err := deployPublicationAccess(context.Background(), root, config); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(remoteDir + ".access.json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), credentials.Key) {
		t.Fatal("secret did not arrive")
	}
	info, err := os.Stat(remoteDir + ".access.json")
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("private file permissions are not 0600")
	}
	args, err := os.ReadFile(arguments)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(args), credentials.Key) || strings.Contains(string(args), credentials.PasswordHash) {
		t.Fatal("secrets leaked into SSH arguments")
	}
	config.PasswordProtected = false
	if _, err = deployPublicationAccess(context.Background(), root, config); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(remoteDir + ".access.json"); !os.IsNotExist(err) {
		t.Fatal("private file retained after disabling protection")
	}
}
