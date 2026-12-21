package shop

// Item is a placeholder model for future tail-stock direct redemption (Phase 2 roadmap).
type Item struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	PointsPrice int64  `json:"points_price"`
	Status      string `json:"status"`
}

type Response struct {
	Enabled bool   `json:"enabled"`
	Message string `json:"message"`
	Items   []Item `json:"items"`
}

// Placeholder returns a stub response showing how tail inventory can route into a points shop
// without bloating the MVP lottery code.
func Placeholder() Response {
	return Response{
		Enabled: false,
		Message: "积分商店（尾货直兑）为二期演进预留接口，当前 Demo 暂不实现交易逻辑。",
		Items: []Item{
			{ID: "s1", Name: "YOYO 萌趣歪头盲盒（尾货直兑预留）", PointsPrice: 500, Status: "COMING_SOON"},
			{ID: "s2", Name: "YOYO 徽章贴纸纪念包（积分兜底预留）", PointsPrice: 200, Status: "COMING_SOON"},
		},
	}
}
