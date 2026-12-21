package api

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"miniso-yoyo-lottery/internal/member"
)

func (s *Server) registerMemberRoutes(api *gin.RouterGroup) {
	api.POST("/members/register", s.registerMember)
	api.POST("/members/login", s.loginMember)
	api.GET("/members/:id/summary", s.getMemberSummary)
}

// POST /api/members/register - Register member and grant 1000 points (R1).
func (s *Server) registerMember(c *gin.Context) {
	var req struct {
		Phone    string `json:"phone"`
		Nickname string `json:"nickname"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数格式错误"})
		return
	}
	m, bal, err := s.Lottery.Register(c.Request.Context(), req.Phone, req.Nickname)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, member.ErrPhoneExists) {
			status = http.StatusConflict
		} else if errors.Is(err, member.ErrInvalidPhone) {
			status = http.StatusBadRequest
		}
		c.JSON(status, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusCreated, gin.H{"member": m, "balance": bal})
}

// POST /api/members/login - Quick login by phone for demo convenience (no duplicate bonus).
func (s *Server) loginMember(c *gin.Context) {
	var req struct {
		Phone string `json:"phone"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数格式错误"})
		return
	}
	m, err := s.Member.GetByPhone(c.Request.Context(), req.Phone)
	if err != nil {
		if errors.Is(err, member.ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "手机号未注册"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	bal, err := s.Points.GetBalance(c.Request.Context(), m.ID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"member": m, "balance": bal})
}

// GET /api/members/:id/summary - Assemble member profile, points balance, ledgers, and draw orders.
func (s *Server) getMemberSummary(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的会员ID"})
		return
	}
	m, err := s.Member.GetByID(c.Request.Context(), id)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, member.ErrNotFound) {
			status = http.StatusNotFound
		}
		c.JSON(status, gin.H{"error": err.Error()})
		return
	}
	bal, err := s.Points.GetBalance(c.Request.Context(), id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	ledgers, err := s.Points.ListLedgers(c.Request.Context(), id, 50)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	orders, err := s.Lottery.ListOrdersByMember(c.Request.Context(), id, 50)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"member":  m,
		"balance": bal,
		"ledgers": ledgers,
		"orders":  orders,
	})
}
