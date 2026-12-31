package main

import (
	"crypto/tls"
	"embed"
	"flag"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"
	"wcdog/internal/center"
)

//go:embed ui
var assets embed.FS

func main() {
	addr := flag.String("listen", "127.0.0.1:8787", "中心监听地址")
	dir := flag.String("data", "", "中心数据目录")
	cert := flag.String("cert", "", "HTTPS 证书链 PEM")
	key := flag.String("key", "", "HTTPS 私钥 PEM")
	initOTP := flag.Bool("init-totp", false, "在本机初始化动态验证码后退出")
	flag.Parse()
	if *dir == "" {
		p, err := os.UserConfigDir()
		if err != nil {
			log.Fatal(err)
		}
		*dir = filepath.Join(p, "WCDog-Center")
	}
	host, _, e := net.SplitHostPort(*addr)
	if e != nil {
		log.Fatal(e)
	}
	local := net.ParseIP(host).IsLoopback()
	secure := *cert != "" && *key != ""
	if (!local && !secure) || ((*key == "") != (*cert == "")) {
		log.Fatal("远程访问需同时配置 -cert 与 -key")
	}
	if err := os.MkdirAll(*dir, 0700); err != nil {
		log.Fatal(err)
	}
	otpPath := filepath.Join(*dir, "admin.totp")
	if *initOTP {
		if err := center.InitOTP(otpPath, os.Stdout); err != nil {
			log.Fatal(err)
		}
		return
	}
	db, err := center.Open(filepath.Join(*dir, "center.db"), local)
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	if err = db.LoadOTP(otpPath); err != nil {
		log.Fatal(err)
	}
	root, _ := fs.Sub(assets, "ui")
	srv := http.Server{Addr: *addr, Handler: db.Handler(http.FileServer(http.FS(root))), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 12 * time.Second, WriteTimeout: 20 * time.Second, IdleTimeout: 60 * time.Second, TLSConfig: &tls.Config{MinVersion: tls.VersionTLS12}}
	if secure {
		log.Print("WCDog https://", *addr)
		log.Fatal(srv.ListenAndServeTLS(*cert, *key))
	}
	log.Print("WCDog http://", *addr, "   数据目录 ", *dir)
	log.Fatal(srv.ListenAndServe())
}
