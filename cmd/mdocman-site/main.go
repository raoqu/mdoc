package main

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"mdocman/internal/publishedsite"
)

func main() {
	root := os.Getenv("SITE_ROOT")
	domain := os.Getenv("SITE_DOMAIN")
	if domain == "" {
		domain = publishedsite.DefaultDomain
	}
	if len(os.Args) > 1 {
		if len(os.Args) != 2 || os.Args[1] != "register" || root == "" {
			log.Fatal("用法：SITE_ROOT=/站点根目录 mdocman-site register < registration.json")
		}
		var registration publishedsite.Registration
		if err := json.NewDecoder(io.LimitReader(os.Stdin, 64<<10)).Decode(&registration); err != nil {
			log.Fatal(err)
		}
		if err := publishedsite.Register(root, domain, registration); err != nil {
			log.Fatal(err)
		}
		fmt.Println("站点域名及访问模式已更新")
		return
	}
	port := os.Getenv("SITE_PORT")
	if port == "" {
		port = "8090"
	}
	dir := os.Getenv("SITE_DIR")
	if dir == "" {
		dir = "public-site"
	}
	dir = filepath.Clean(dir)
	authFile := os.Getenv("SITE_AUTH_FILE")
	if authFile == "" {
		authFile = dir + ".access.json"
	}
	address := os.Getenv("SITE_ADDR")
	if address == "" {
		address = "127.0.0.1:" + port
	}
	var h http.Handler = publishedsite.NewHandler(dir, authFile, os.Getenv("SITE_BASE_PATH"))
	if root != "" {
		h = publishedsite.NewGateway(root, domain)
		dir = root + "（*." + domain + "）"
	}
	fmt.Printf("Mdocman 发布端: http://%s（%s）\n", address, dir)
	log.Fatal((&http.Server{Addr: address, Handler: h, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 60 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 << 10}).ListenAndServe())
}
