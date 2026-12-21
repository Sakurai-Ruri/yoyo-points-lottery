package api

import (
	"net/http"
	"os"
	"path/filepath"

	"github.com/gin-gonic/gin"
	"miniso-yoyo-lottery/internal/inventory"
	"miniso-yoyo-lottery/internal/lottery"
	"miniso-yoyo-lottery/internal/member"
	"miniso-yoyo-lottery/internal/points"
)

// Server holds the 4 isolated domain services and registers HTTP handlers by business domain.
type Server struct {
	Member    *member.Service
	Points    *points.Service
	Inventory *inventory.Service
	Lottery   *lottery.Service
}

func NewServer(mem *member.Service, pts *points.Service, inv *inventory.Service, lot *lottery.Service) *Server {
	return &Server{
		Member:    mem,
		Points:    pts,
		Inventory: inv,
		Lottery:   lot,
	}
}

// Setup registers middleware, grouped API routes, and optional static frontend assets.
func (s *Server) Setup(r *gin.Engine, webDist string) {
	// CORS for local Vite dev server.
	r.Use(func(c *gin.Context) {
		c.Header("Access-Control-Allow-Origin", "*")
		c.Header("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		c.Header("Access-Control-Allow-Headers", "Content-Type, Authorization")
		if c.Request.Method == http.MethodOptions {
			c.AbortWithStatus(http.StatusNoContent)
			return
		}
		c.Next()
	})

	api := r.Group("/api")
	{
		api.GET("/health", func(c *gin.Context) {
			c.JSON(http.StatusOK, gin.H{"ok": true, "service": "miniso-yoyo-lottery"})
		})

		s.registerMemberRoutes(api)
		s.registerLotteryRoutes(api)
		s.registerAdminRoutes(api)
	}

	// Serve built React frontend if present (single-binary Debian deployment).
	if info, err := os.Stat(webDist); err == nil && info.IsDir() {
		r.Static("/assets", filepath.Join(webDist, "assets"))
		r.NoRoute(func(c *gin.Context) {
			indexPath := filepath.Join(webDist, "index.html")
			if _, err := os.Stat(indexPath); err == nil {
				c.File(indexPath)
				return
			}
			c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
		})
	}
}
