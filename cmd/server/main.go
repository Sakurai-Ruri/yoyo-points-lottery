package main

import (
	"flag"
	"log/slog"
	"path/filepath"

	"github.com/gin-gonic/gin"
	"miniso-yoyo-lottery/internal/api"
	"miniso-yoyo-lottery/internal/inventory"
	"miniso-yoyo-lottery/internal/lottery"
	"miniso-yoyo-lottery/internal/member"
	"miniso-yoyo-lottery/internal/points"
)

func main() {
	addr := flag.String("addr", ":8080", "HTTP listen address")
	dataDir := flag.String("data-dir", "./data", "Directory storing the 4 isolated SQLite databases")
	webDist := flag.String("web-dist", "./web/dist", "Path to built React static assets")
	flag.Parse()

	memSvc, err := member.NewService(filepath.Join(*dataDir, "member.db"))
	if err != nil {
		panic("init member service: " + err.Error())
	}
	defer memSvc.Close()

	ptsSvc, err := points.NewService(filepath.Join(*dataDir, "points.db"))
	if err != nil {
		panic("init points service: " + err.Error())
	}
	defer ptsSvc.Close()

	invSvc, err := inventory.NewService(filepath.Join(*dataDir, "inventory.db"), lottery.DefaultInventoryItems())
	if err != nil {
		panic("init inventory service: " + err.Error())
	}
	defer invSvc.Close()

	lotSvc, err := lottery.NewService(filepath.Join(*dataDir, "lottery.db"), memSvc, ptsSvc, invSvc)
	if err != nil {
		panic("init lottery service: " + err.Error())
	}
	defer lotSvc.Close()

	r := gin.New()
	r.Use(gin.Recovery(), gin.Logger())

	srv := api.NewServer(memSvc, ptsSvc, invSvc, lotSvc)
	srv.Setup(r, *webDist)

	slog.Info("YOYO lottery server starting", "addr", *addr, "data_dir", *dataDir)
	if err := r.Run(*addr); err != nil {
		panic(err)
	}
}
