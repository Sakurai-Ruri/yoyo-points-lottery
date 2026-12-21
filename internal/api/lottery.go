package api

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"miniso-yoyo-lottery/internal/lottery"
	"miniso-yoyo-lottery/internal/member"
	"miniso-yoyo-lottery/internal/points"
	"miniso-yoyo-lottery/internal/shop"
)

func (s *Server) registerLotteryRoutes(api *gin.RouterGroup) {
	api.GET("/lottery/pool", s.getPool)
	api.POST("/lottery/draw", s.draw)
	api.POST("/lottery/orders/:orderNo/refund", s.refundOrder)

	api.POST("/activity/strategy", s.setStrategy)
	api.POST("/activity/status", s.setActivityStatus)

	// Phase 2 placeholder for tail-stock direct redemption shop.
	api.GET("/shop/items", func(c *gin.Context) {
		c.JSON(http.StatusOK, shop.Placeholder())
	})
}

// GET /api/lottery/pool - Live prize stock and dynamic effective probabilities.
func (s *Server) getPool(c *gin.Context) {
	pool, err := s.Lottery.GetPoolStatus(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, pool)
}

// POST /api/lottery/draw - Execute one draw (R2 + R3 + R4 auto-refund + R5).
func (s *Server) draw(c *gin.Context) {
	var req struct {
		MemberID int64 `json:"member_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.MemberID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请先注册或登录会员"})
		return
	}
	res, err := s.Lottery.Draw(c.Request.Context(), req.MemberID)
	if err != nil {
		status := http.StatusInternalServerError
		switch {
		case errors.Is(err, member.ErrNotFound):
			status = http.StatusNotFound
		case errors.Is(err, points.ErrInsufficientPoints),
			errors.Is(err, lottery.ErrSoldOut),
			errors.Is(err, lottery.ErrActivityStopped):
			status = http.StatusBadRequest
		}
		c.JSON(status, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, res)
}

// POST /api/lottery/orders/:orderNo/refund - User-initiated refund and stock restore (R4).
func (s *Server) refundOrder(c *gin.Context) {
	var req struct {
		MemberID int64 `json:"member_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.MemberID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "缺少有效的 member_id"})
		return
	}
	res, err := s.Lottery.RefundOrder(c.Request.Context(), req.MemberID, c.Param("orderNo"))
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, lottery.ErrCannotRefund) {
			status = http.StatusBadRequest
		}
		c.JSON(status, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, res)
}

// POST /api/activity/strategy - Switch R5 strategy (A / B / C).
func (s *Server) setStrategy(c *gin.Context) {
	var req struct {
		Strategy string `json:"strategy"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "参数错误"})
		return
	}
	if err := s.Lottery.SetStrategy(c.Request.Context(), req.Strategy); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	pool, _ := s.Lottery.GetPoolStatus(c.Request.Context())
	c.JSON(http.StatusOK, pool)
}

// POST /api/activity/status - Explicit ops stop/resume switch (OPEN / STOPPED).
func (s *Server) setActivityStatus(c *gin.Context) {
	var req struct {
		Status string `json:"status"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "参数错误"})
		return
	}
	if err := s.Lottery.SetActivityStatus(c.Request.Context(), req.Status); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	pool, _ := s.Lottery.GetPoolStatus(c.Request.Context())
	c.JSON(http.StatusOK, pool)
}
