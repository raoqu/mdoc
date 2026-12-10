package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"path"
	"strings"

	"mdocman/internal/publishedsite"
)

func publicationSiteID() string { return "kb-" + strings.ToLower(rand.Text()) }

func publicationSiteURL(subdomain string) string {
	return "https://" + subdomain + "." + publishedsite.DefaultDomain + "/"
}

func publicationSiteTarget(server, id string) string {
	return server + ":" + path.Join(publishedsite.DefaultRoot, id, "public") + "/"
}

func publicationSubdomain(baseURL string) string {
	u, err := url.Parse(baseURL)
	if err != nil || !strings.HasSuffix(strings.ToLower(u.Hostname()), "."+publishedsite.DefaultDomain) {
		return ""
	}
	return strings.TrimSuffix(strings.ToLower(u.Hostname()), "."+publishedsite.DefaultDomain)
}

func (c publicationConfig) managedSite() bool {
	u, err := url.Parse(c.BaseURL)
	return err == nil && strings.HasSuffix(strings.ToLower(u.Hostname()), "."+publishedsite.DefaultDomain)
}

func publicationRemoteRoot(config publicationConfig) (string, error) {
	parts := strings.SplitN(config.DeployTarget, ":", 2)
	if len(parts) != 2 || !publishedsite.ValidSiteLabel(config.SiteID) {
		return "", errors.New("知识库缺少有效的站点 ID 或发布目录")
	}
	directory := strings.TrimRight(parts[1], "/")
	if !strings.HasSuffix(directory, "/"+config.SiteID+"/public") {
		return "", fmt.Errorf("子域名站点的发布目录必须以 /%s/public/ 结尾", config.SiteID)
	}
	return path.Dir(path.Dir(directory)), nil
}

func normalizePublicationDomain(data []byte, previous publicationConfig, config *publicationConfig) error {
	// Identity belongs to the knowledge base, never to an imported config file.
	config.SiteID = previous.SiteID
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	if _, supplied := fields["subdomain"]; supplied && config.Subdomain != previous.Subdomain && config.Subdomain != "" {
		config.Subdomain = strings.ToLower(strings.TrimSpace(config.Subdomain))
		if !publishedsite.ValidSiteLabel(config.Subdomain) {
			return errors.New("子域名需为 1–63 位小写字母、数字或连字符，首尾不能是连字符")
		}
		config.BaseURL = publicationSiteURL(config.Subdomain)
		if !previous.managedSite() {
			server := strings.SplitN(config.DeployTarget, ":", 2)[0]
			config.DeployTarget = publicationSiteTarget(server, config.SiteID)
		}
	} else if _, supplied := fields["baseURL"]; supplied {
		config.Subdomain = publicationSubdomain(config.BaseURL)
		if config.Subdomain != "" && !previous.managedSite() {
			server := strings.SplitN(config.DeployTarget, ":", 2)[0]
			config.DeployTarget = publicationSiteTarget(server, config.SiteID)
		}
	}
	return nil
}

func registerPublicationSite(ctx context.Context, config publicationConfig) (string, error) {
	root, err := publicationRemoteRoot(config)
	if err != nil {
		return "", err
	}
	registration := publishedsite.Registration{ID: config.SiteID, Host: config.Subdomain + "." + publishedsite.DefaultDomain, PasswordProtected: config.PasswordProtected}
	input, err := json.Marshal(registration)
	if err != nil {
		return "", err
	}
	server := strings.SplitN(config.DeployTarget, ":", 2)[0]
	// Paths have already passed validateDeployTarget. JSON goes through stdin,
	// and the remote binary serializes updates and rejects duplicate hostnames.
	script := fmt.Sprintf("SITE_ROOT='%s' /usr/local/bin/mdocman-site register", root)
	command := exec.CommandContext(ctx, "ssh", "-T", "-o", "BatchMode=yes", "-o", "ConnectTimeout=15", "--", server, script)
	command.Stdin = strings.NewReader(string(input))
	output, err := command.CombinedOutput()
	if err != nil {
		return string(output), fmt.Errorf("注册知识库子域名失败：%w\n%s", err, output)
	}
	return string(output), nil
}
