package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"mdocman/internal/publishedsite"
)

func (c publicationConfig) credentials() publishedsite.Credentials {
	return publishedsite.Credentials{PasswordHash: c.AccessPasswordHash, Key: c.AccessKey}
}

// Responses and theme/build manifests never expose credentials, including to
// the management UI. Only the per-knowledge-base private config stores them.
func publicPublicationConfig(config publicationConfig) any {
	configured := config.AccessPasswordHash != "" && config.AccessKey != ""
	config.AccessPasswordHash, config.AccessKey = "", ""
	return struct {
		publicationConfig
		PasswordConfigured bool `json:"passwordConfigured"`
	}{config, configured}
}

func decodePublicationConfig(data []byte, previous publicationConfig) (publicationConfig, error) {
	config := previous
	if err := json.Unmarshal(data, &config); err != nil {
		return config, err
	}
	if err := normalizePublicationDomain(data, previous, &config); err != nil {
		return config, err
	}
	// Credential fields are internal, never writable by configuration clients.
	config.AccessPasswordHash, config.AccessKey = previous.AccessPasswordHash, previous.AccessKey
	var input struct {
		AccessPassword string `json:"accessPassword"`
	}
	if err := json.Unmarshal(data, &input); err != nil {
		return config, err
	}
	if !config.PasswordProtected {
		config.AccessPasswordHash, config.AccessKey = "", ""
	} else if input.AccessPassword != "" {
		credentials, err := publishedsite.NewCredentials(input.AccessPassword)
		if err != nil {
			return config, err
		}
		config.AccessPasswordHash, config.AccessKey = credentials.PasswordHash, credentials.Key
	}
	return config, validatePublicationConfig(config)
}

// Refuse protected deployments to a plain static host. This probe contains no
// credentials and must reach the gateway at the configured public URL.
func checkPublicationGateway(ctx context.Context, baseURL string) error {
	return checkPublicationSiteGateway(ctx, baseURL, "", "")
}

func checkPublicationSiteGateway(ctx context.Context, baseURL, siteID, directory string) error {
	timeout := 10 * time.Second
	transport := http.DefaultTransport
	if siteID != "" {
		// The first request to a newly registered hostname also provisions its
		// certificate during the TLS handshake. Client.Timeout alone does not
		// override DefaultTransport's shorter TLSHandshakeTimeout (10 seconds).
		timeout = 45 * time.Second
		if defaultTransport, ok := http.DefaultTransport.(*http.Transport); ok {
			managedTransport := defaultTransport.Clone()
			managedTransport.TLSHandshakeTimeout = timeout
			defer managedTransport.CloseIdleConnections()
			transport = managedTransport
		}
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/_mdoc/health", nil)
	if err != nil {
		return err
	}
	client := &http.Client{Transport: transport, Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	u, _ := url.Parse(baseURL)
	for {
		response, requestErr := client.Do(request)
		retry := false
		if requestErr != nil {
			err = requestErr
			var verificationError *tls.CertificateVerificationError
			retry = !errors.As(requestErr, &verificationError)
		} else {
			response.Body.Close()
			switch {
			case response.StatusCode != http.StatusOK:
				err = fmt.Errorf("发布服务返回 HTTP %d", response.StatusCode)
				retry = response.StatusCode == 502 || response.StatusCode == 503 || response.StatusCode == 504
			case response.Header.Get("X-Mdoc-Site-Protocol") != "1" || response.Header.Get("X-Mdoc-Site-Base-Path") != strings.TrimRight(u.Path, "/")+"/":
				err = errors.New("发布服务协议或 URL 前缀不匹配")
			case siteID != "" && response.Header.Get("X-Mdoc-Site-ID") != siteID:
				err = errors.New("域名未指向当前知识库")
			case directory != "" && response.Header.Get("X-Mdoc-Site-Directory") != directory:
				err = errors.New("服务器实际发布目录与配置不一致")
			default:
				return nil
			}
		}
		if ctx.Err() != nil {
			err = ctx.Err()
			break
		}
		if siteID == "" || !retry {
			break
		}
		// Retry transient certificate/connection failures within the same total
		// deadline. Wrong identity, redirects and untrusted certificates fail now.
		timer := time.NewTimer(time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			err = ctx.Err()
		case <-timer.C:
		}
	}
	return fmt.Errorf("发布服务检查失败：%w；未上传文档。请确认 HTTPS 代理及站点配置后重新发布（docs/文档发布.md）", err)
}

// A successful health probe only checks routing. Verify the actual deployed
// content after the bundle and credentials arrive, before reporting success.
func checkPublicationAvailability(ctx context.Context, config publicationConfig) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, config.BaseURL, nil)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(request)
	if err != nil {
		return fmt.Errorf("内容已上传，但无法验证线上访问状态：%w；请重新发布", err)
	}
	defer response.Body.Close()
	expected := http.StatusOK
	if config.PasswordProtected {
		expected = http.StatusUnauthorized
	}
	if response.StatusCode != expected || response.Header.Get("X-Mdoc-Site-ID") != config.SiteID {
		return fmt.Errorf("内容已上传，但线上访问检查未通过（HTTP %d）；请检查加密包和访问配置后重新发布", response.StatusCode)
	}
	return nil
}

func deployPublicationAccess(ctx context.Context, root string, config publicationConfig) (string, error) {
	parts := strings.SplitN(config.DeployTarget, ":", 2)
	remote := strings.TrimRight(parts[1], "/") + ".access.json"
	// validateDeployTarget restricts these paths to shell-safe characters.
	var script string
	var input []byte
	var err error
	if config.PasswordProtected {
		input, err = os.ReadFile(filepath.Join(root, "current", "access.json"))
		if err != nil {
			return "", err
		}
		script = fmt.Sprintf("set -eu; umask 077; tmp=$(mktemp '%s.XXXXXX'); trap 'rm -f \"$tmp\"' EXIT; cat > \"$tmp\"; chmod 600 \"$tmp\"; mv -f \"$tmp\" '%s'", remote, remote)
	} else {
		script = "rm -f -- '" + remote + "'"
	}
	command := exec.CommandContext(ctx, "ssh", "-T", "-o", "BatchMode=yes", "-o", "ConnectTimeout=15", "--", parts[0], script)
	command.Stdin = strings.NewReader(string(input))
	output, err := command.CombinedOutput()
	if err != nil {
		return string(output), fmt.Errorf("更新服务端访问配置失败：%w\n%s", err, output)
	}
	return string(output), nil
}
