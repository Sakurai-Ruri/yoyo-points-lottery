package api

import (
	"crypto/rand"
	"math"
	"math/big"
	"net/http"

	"github.com/gin-gonic/gin"
	"miniso-yoyo-lottery/internal/lottery"
	"miniso-yoyo-lottery/internal/reconcile"
)

func (s *Server) registerAdminRoutes(api *gin.RouterGroup) {
	api.POST("/admin/inject-fault", s.setInjectFault)
	api.GET("/admin/reconcile", s.reconcileAll)
	api.POST("/admin/reset", s.resetDemo)
	api.POST("/admin/chi-square", s.runChiSquare)
}

// POST /api/admin/inject-fault - Toggle simulated inventory failure to demo R4 auto-refund.
func (s *Server) setInjectFault(c *gin.Context) {
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "参数错误"})
		return
	}
	s.Inventory.SetInjectFault(req.Enabled)
	c.JSON(http.StatusOK, gin.H{"inject_fault": s.Inventory.IsInjectFault()})
}

// GET /api/admin/reconcile - 4-way invariant check across member, points, inventory, and lottery.
func (s *Server) reconcileAll(c *gin.Context) {
	report, err := reconcile.Check(c.Request.Context(), s.Member, s.Points, s.Inventory, s.Lottery)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, report)
}

// POST /api/admin/reset - Reset all 4 isolated SQLite databases to initial demo state.
func (s *Server) resetDemo(c *gin.Context) {
	if err := s.Lottery.ResetDemo(c.Request.Context()); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	pool, _ := s.Lottery.GetPoolStatus(c.Request.Context())
	c.JSON(http.StatusOK, gin.H{"ok": true, "pool": pool})
}

// POST /api/admin/chi-square - Infinite-stock Chi-Square goodness-of-fit test (4.4).
func (s *Server) runChiSquare(c *gin.Context) {
	var req struct {
		Samples int64 `json:"samples"`
	}
	_ = c.ShouldBindJSON(&req)
	samples := req.Samples
	if samples <= 0 {
		samples = 100000
	}
	if samples > 500000 {
		samples = 500000
	}

	prizes := lottery.DefaultPrizes()
	counts := make(map[string]int64, len(prizes))
	maxW := big.NewInt(lottery.TotalWeightBP)
	for i := int64(0); i < samples; i++ {
		rn, err := rand.Int(rand.Reader, maxW)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		p, err := lottery.PickPrize(prizes, rn.Int64())
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		counts[p.PrizeID]++
	}

	type row struct {
		PrizeID     string  `json:"prize_id"`
		Tier        string  `json:"tier"`
		Name        string  `json:"name"`
		ConfigPct   float64 `json:"config_pct"`
		Expected    float64 `json:"expected"`
		Observed    int64   `json:"observed"`
		ObservedPct float64 `json:"observed_pct"`
		Chi2Contrib float64 `json:"chi2_contrib"`
	}
	rows := make([]row, 0, len(prizes))
	var chi2 float64
	for _, p := range prizes {
		exp := float64(samples) * float64(p.WeightBP) / float64(lottery.TotalWeightBP)
		obs := counts[p.PrizeID]
		contrib := math.Pow(float64(obs)-exp, 2) / exp
		chi2 += contrib
		rows = append(rows, row{
			PrizeID:     p.PrizeID,
			Tier:        p.Tier,
			Name:        p.Name,
			ConfigPct:   float64(p.WeightBP) / 100.0,
			Expected:    exp,
			Observed:    obs,
			ObservedPct: float64(obs) / float64(samples) * 100.0,
			Chi2Contrib: contrib,
		})
	}

	c.JSON(http.StatusOK, gin.H{
		"samples":            samples,
		"degrees_of_freedom": len(prizes) - 1,
		"critical_value":     11.345,
		"alpha":              0.01,
		"chi2":               chi2,
		"pass":               chi2 < 11.345,
		"rows":               rows,
	})
}
