import React, { useEffect, useState, useCallback } from 'react'

async function api(path, options = {}) {
  const res = await fetch(path, {
    headers: { 'Content-Type': 'application/json' },
    ...options,
  })
  const data = await res.json().catch(() => ({}))
  if (!res.ok) {
    throw new Error(data.error || `请求失败 (${res.status})`)
  }
  return data
}

const STATUS_LABELS = {
  WON_UNSHIPPED: { text: '已中奖·未发货', cls: 'green' },
  THANKS: { text: '谢谢参与', cls: 'gray' },
  FAILED_REFUNDED: { text: '异常自动退分', cls: 'amber' },
  REFUNDING: { text: '退款处理中', cls: 'amber' },
  REFUNDED: { text: '已退货并回补库存', cls: 'gray' },
}

const LEDGER_LABELS = {
  REGISTER_GRANT: '注册赠送',
  DRAW_DEDUCT: '盲盒抽奖',
  AUTO_REFUND: '系统异常退回',
  USER_REFUND: '主动退款退回',
}

export default function App() {
  const [tab, setTab] = useState('play')
  const [pool, setPool] = useState(null)
  const [member, setMember] = useState(null)
  const [balance, setBalance] = useState(0)
  const [orders, setOrders] = useState([])
  const [ledgers, setLedgers] = useState([])
  const [shop, setShop] = useState(null)
  const [phone, setPhone] = useState('13800138000')
  const [nickname, setNickname] = useState('YOYO潮玩粉')
  const [toast, setToast] = useState(null)
  const [drawing, setDrawing] = useState(false)
  const [drawPhase, setDrawPhase] = useState('')
  const [drawProgress, setDrawProgress] = useState(0)
  const [lastResult, setLastResult] = useState(null)
  const [recordTab, setRecordTab] = useState('orders')

  // Admin & observability state
  const [reconcile, setReconcile] = useState(null)
  const [chi2, setChi2] = useState(null)
  const [chiLoading, setChiLoading] = useState(false)

  const showToast = (kind, text) => setToast({ kind, text })

  const loadPool = useCallback(async () => {
    const data = await api('/api/lottery/pool')
    setPool(data)
  }, [])

  const loadMember = useCallback(async (memberId) => {
    const data = await api(`/api/members/${memberId}/summary`)
    setMember(data.member)
    setBalance(data.balance)
    setOrders(data.orders || [])
    setLedgers(data.ledgers || [])
  }, [])

  const loadReconcile = useCallback(async () => {
    const data = await api('/api/admin/reconcile')
    setReconcile(data)
  }, [])

  useEffect(() => {
    loadPool().catch((e) => showToast('err', e.message))
    api('/api/shop/items').then(setShop).catch(() => {})
    loadReconcile().catch(() => {})
  }, [loadPool, loadReconcile])

  const handleRegister = async () => {
    try {
      const data = await api('/api/members/register', {
        method: 'POST',
        body: JSON.stringify({ phone, nickname }),
      })
      await loadMember(data.member.id)
      await loadReconcile()
      showToast('ok', `注册成功！已赠送 1000 积分`)
    } catch (e) {
      showToast('err', e.message)
    }
  }

  const handleLogin = async () => {
    try {
      const data = await api('/api/members/login', {
        method: 'POST',
        body: JSON.stringify({ phone }),
      })
      await loadMember(data.member.id)
      showToast('ok', `欢迎回来，${data.member.nickname}`)
    } catch (e) {
      showToast('err', e.message)
    }
  }

  const handleDraw = async () => {
    if (!member) {
      showToast('warn', '请先注册或登录会员')
      return
    }
    const MIN_REVEAL_MS = 5000 // 5s suspense animation; backend runs immediately in parallel
    const TIMEOUT_MS = 8000    // Frontend safety fallback if backend takes too long

    setDrawing(true)
    setLastResult(null)
    setDrawPhase('摇盒中 · 请求已发送至后端服务...')
    setDrawProgress(10)

    const startAt = Date.now()
    const controller = new AbortController()
    const timeoutId = setTimeout(() => controller.abort(), TIMEOUT_MS)

    const ticker = setInterval(() => {
      const elapsed = Date.now() - startAt
      const pct = Math.min(95, Math.round((elapsed / MIN_REVEAL_MS) * 100))
      setDrawProgress(pct)
      if (elapsed > 3500) {
        setDrawPhase('正在揭晓 · 即将返回最终结果...')
      } else if (elapsed > 1600) {
        setDrawPhase('拆封盲盒中 · 等待权益与库存校验...')
      }
    }, 120)

    try {
      // Backend handles all business logic, stock deduction, and R4 compensation.
      const res = await api('/api/lottery/draw', {
        method: 'POST',
        body: JSON.stringify({ member_id: member.id }),
        signal: controller.signal,
      })
      clearTimeout(timeoutId)

      // Keep suspense until 5s finishes (never alters backend result).
      const remaining = MIN_REVEAL_MS - (Date.now() - startAt)
      if (remaining > 0) {
        await new Promise((r) => setTimeout(r, remaining))
      }

      setDrawProgress(100)
      setLastResult(res)
      if (res.order.status === 'FAILED_REFUNDED') {
        showToast('warn', res.note || '系统异常，积分已自动退还')
      } else if (res.order.is_physical) {
        showToast('ok', `恭喜抽中 ${res.order.tier}：${res.order.prize_name}！`)
      } else {
        showToast('warn', res.note || '获得 YOYO 每日治愈签，再接再厉～')
      }
      await Promise.all([loadPool(), loadMember(member.id), loadReconcile()])
    } catch (e) {
      clearTimeout(timeoutId)
      if (e.name === 'AbortError') {
        showToast('warn', '系统繁忙，响应超时。请稍后刷新查看中奖记录与积分流水（勿重复连点）。')
      } else {
        // Show exact error returned by backend.
        showToast('err', e.message)
      }
      await loadPool()
    } finally {
      clearTimeout(timeoutId)
      clearInterval(ticker)
      setDrawing(false)
      setDrawPhase('')
      setDrawProgress(0)
    }
  }

  const handleRefund = async (orderNo) => {
    try {
      const res = await api(`/api/lottery/orders/${orderNo}/refund`, {
        method: 'POST',
        body: JSON.stringify({ member_id: member.id }),
      })
      showToast('ok', res.note || '退款成功，已回补库存')
      await Promise.all([loadPool(), loadMember(member.id), loadReconcile()])
    } catch (e) {
      showToast('err', e.message)
    }
  }

  const switchStrategy = async (strategy) => {
    try {
      const data = await api('/api/activity/strategy', {
        method: 'POST',
        body: JSON.stringify({ strategy }),
      })
      setPool(data)
      showToast('ok', `已切换至策略 ${strategy}`)
    } catch (e) {
      showToast('err', e.message)
    }
  }

  const toggleActivity = async () => {
    const next = pool?.activity_status === 'OPEN' ? 'STOPPED' : 'OPEN'
    try {
      const data = await api('/api/activity/status', {
        method: 'POST',
        body: JSON.stringify({ status: next }),
      })
      setPool(data)
      showToast('ok', next === 'OPEN' ? '活动已恢复' : '活动已由运营停止')
    } catch (e) {
      showToast('err', e.message)
    }
  }

  const toggleFault = async () => {
    const next = !pool?.inject_fault
    try {
      await api('/api/admin/inject-fault', {
        method: 'POST',
        body: JSON.stringify({ enabled: next }),
      })
      await loadPool()
      showToast(next ? 'warn' : 'ok', next ? '已开启库存异常注入（下次抽奖将触发 R4 自动退分）' : '已关闭库存异常注入')
    } catch (e) {
      showToast('err', e.message)
    }
  }

  const handleReset = async () => {
    try {
      const data = await api('/api/admin/reset', { method: 'POST' })
      setPool(data.pool)
      setMember(null)
      setBalance(0)
      setOrders([])
      setLedgers([])
      setLastResult(null)
      await loadReconcile()
      showToast('ok', '演示数据已全部重置（4 个独立 SQLite 库已清空并补满库存）')
    } catch (e) {
      showToast('err', e.message)
    }
  }

  const runChiSquare = async (samples = 100000) => {
    setChiLoading(true)
    try {
      const data = await api('/api/admin/chi-square', {
        method: 'POST',
        body: JSON.stringify({ samples }),
      })
      setChi2(data)
    } catch (e) {
      showToast('err', e.message)
    } finally {
      setChiLoading(false)
    }
  }

  return (
    <div className="app">
      <header className="topbar">
        <div className="brand">
          <div className="brand-mark">YO</div>
          <div>
            <h1>MINISO × YOYO 积分盲盒</h1>
            <p>4 服务独立 SQLite 架构 · 实时余量透明抽奖箱</p>
          </div>
        </div>
        <div className="tabs">
          <button className={`tab ${tab === 'play' ? 'active' : ''}`} onClick={() => setTab('play')}>
            抽盒大厅
          </button>
          <button className={`tab ${tab === 'admin' ? 'active' : ''}`} onClick={() => setTab('admin')}>
            运营与校验台
          </button>
        </div>
      </header>

      {toast && (
        <div className={`toast ${toast.kind}`}>
          {toast.text}
        </div>
      )}

      {tab === 'play' ? (
        <div className="grid">
          <div>
            {/* Member Card */}
            <section className="card">
              <div className="card-title">
                <span>会员中心（R1 注册赠 1000 积分）</span>
                {member && <span className="pill red">当前积分：{balance}</span>}
              </div>
              {!member ? (
                <div className="input-row">
                  <input className="input" placeholder="手机号" value={phone} onChange={(e) => setPhone(e.target.value)} />
                  <input className="input" placeholder="昵称" value={nickname} onChange={(e) => setNickname(e.target.value)} />
                  <button className="btn" onClick={handleRegister}>注册领 1000 分</button>
                  <button className="btn secondary" onClick={handleLogin}>老会员登录</button>
                </div>
              ) : (
                <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 10 }}>
                  <div>
                    <strong>{member.nickname}</strong>
                    <div className="small muted mono">ID: {member.id} · {member.phone}</div>
                  </div>
                  <button className="btn secondary sm" onClick={() => { setMember(null); setOrders([]); setLedgers([]) }}>切换账号</button>
                </div>
              )}
            </section>

            {/* Draw Box */}
            <section className="card">
              <div className="card-title">
                <span>YOYO 透明抽奖箱</span>
                <div style={{ display: 'flex', gap: 6 }}>
                  {pool && (
                    <span className={`pill ${pool.activity_status === 'OPEN' ? 'green' : 'amber'}`}>
                      {pool.activity_status === 'OPEN' ? '活动进行中' : '运营已停盘'}
                    </span>
                  )}
                  {pool && <span className="pill gray">策略 {pool.strategy}</span>}
                </div>
              </div>

              <div className="hero-box">
                <div className={`yoyo-emoji ${drawing ? 'shake' : ''}`}>🎁</div>
                <div style={{ fontWeight: 700, marginBottom: 4 }}>
                  {pool?.all_physical_sold_out
                    ? '实物奖品已全部抽空（可等待退货回补或由运营停盘）'
                    : `实物总余量 ${pool?.physical_remaining ?? '-'} / ${pool?.physical_total ?? '-'} 件`}
                </div>
                <div className="small muted" style={{ marginBottom: 14 }}>
                  每次消耗 {pool?.draw_cost ?? 100} 积分 · 抽前明示实时余量与有效概率 · 未发货支持退货回池
                </div>
                <button
                  className="btn lg"
                  disabled={drawing || !member || pool?.activity_status !== 'OPEN'}
                  onClick={handleDraw}
                >
                  {drawing ? '正在开盒...' : pool?.activity_status !== 'OPEN' ? '活动已暂停' : '消耗 100 积分 · 抽一发'}
                </button>
                {drawing && (
                  <div className="reveal-stage">
                    <div className="small muted">{drawPhase}</div>
                    <div className="reveal-track">
                      <div className="reveal-fill" style={{ width: `${drawProgress}%` }} />
                    </div>
                  </div>
                )}
                {pool?.inject_fault && (
                  <div className="small" style={{ color: '#d97706', marginTop: 8 }}>
                    ⚠️ 当前已开启「模拟库存故障」：本次抽奖将演示 R4 自动退还 100 积分
                  </div>
                )}
              </div>

              {lastResult && (
                <div className={`toast ${lastResult.order.status === 'FAILED_REFUNDED' ? 'warn' : lastResult.order.is_physical ? 'ok' : 'warn'}`} style={{ marginBottom: 0 }}>
                  <strong>{lastResult.order.tier}：{lastResult.order.prize_name}</strong>
                  <div className="small mono" style={{ marginTop: 2 }}>
                    单号 {lastResult.order.order_no} · 当前余额 {lastResult.balance}
                  </div>
                </div>
              )}
            </section>

            {/* Points Shop Stub */}
            <section className="card">
              <div className="card-title">
                <span>积分商店（尾货直兑演进预留）</span>
                <span className="pill gray">二期规划</span>
              </div>
              <p className="small muted" style={{ margin: '0 0 8px' }}>{shop?.message || '预留接口 GET /api/shop/items'}</p>
              {(shop?.items || []).map((it) => (
                <div className="list-item" key={it.id}>
                  <span>{it.name}</span>
                  <span className="pill gray">{it.points_price} 积分</span>
                </div>
              ))}
            </section>
          </div>

          <div>
            {/* Live Pool Disclosure */}
            <section className="card">
              <div className="card-title">
                <span>实时余量与有效概率公示</span>
                <button className="btn secondary sm" onClick={() => loadPool()}>刷新</button>
              </div>
              {(pool?.prizes || []).map((p) => {
                const pct = p.is_physical && p.total_stock > 0 ? Math.max(0, (p.stock / p.total_stock) * 100) : 100
                const effPct = (p.effective_weight_bp / 100).toFixed(2)
                const basePct = (p.base_weight_bp / 100).toFixed(0)
                return (
                  <div className={`prize-row ${p.sold_out ? 'soldout' : ''}`} key={p.prize_id}>
                    <div className="prize-top">
                      <div>
                        <span className={`pill ${p.sold_out ? 'gray' : p.is_physical ? 'red' : 'gray'}`} style={{ marginRight: 6 }}>
                          {p.tier}
                        </span>
                        <strong>{p.name}</strong>
                      </div>
                      <span className="mono small" style={{ fontWeight: 700 }}>
                        {p.sold_out ? '已抢光（退货回池）' : p.is_physical ? `余 ${p.stock}/${p.total_stock}` : '不限'}
                      </span>
                    </div>
                    <div className="bar-track">
                      <div className={`bar-fill ${p.sold_out ? 'muted' : p.is_physical ? '' : 'green'}`} style={{ width: `${pct}%` }} />
                    </div>
                    <div className="prize-sub">
                      <span>基准概率 {basePct}%</span>
                      <span>当前有效概率 <strong style={{ color: '#1f2937' }}>{effPct}%</strong></span>
                    </div>
                  </div>
                )
              })}
            </section>

            {/* Orders & Ledgers */}
            <section className="card">
              <div className="card-title">
                <div className="btn-group">
                  <button className={`btn secondary sm ${recordTab === 'orders' ? 'active' : ''}`} onClick={() => setRecordTab('orders')}>
                    中奖记录 ({orders.length})
                  </button>
                  <button className={`btn secondary sm ${recordTab === 'ledgers' ? 'active' : ''}`} onClick={() => setRecordTab('ledgers')}>
                    积分流水 ({ledgers.length})
                  </button>
                </div>
              </div>
              {!member ? (
                <div className="small muted">注册或登录后查看记录</div>
              ) : recordTab === 'orders' ? (
                orders.length === 0 ? <div className="small muted">暂无抽奖记录</div> : (
                  orders.map((o) => {
                    const st = STATUS_LABELS[o.status] || { text: o.status, cls: 'gray' }
                    return (
                      <div className="list-item" key={o.order_no}>
                        <div>
                          <div><strong>{o.prize_name}</strong> <span className={`pill ${st.cls}`}>{st.text}</span></div>
                          <div className="small muted mono">{o.order_no} · 策略{o.strategy}</div>
                        </div>
                        {o.status === 'WON_UNSHIPPED' && o.is_physical && (
                          <button className="btn secondary sm" onClick={() => handleRefund(o.order_no)}>退货换100分</button>
                        )}
                      </div>
                    )
                  })
                )
              ) : (
                ledgers.length === 0 ? <div className="small muted">暂无积分流水</div> : (
                  ledgers.map((l) => (
                    <div className="list-item" key={l.id}>
                      <div>
                        <div><strong>{LEDGER_LABELS[l.type] || l.type}</strong></div>
                        <div className="small muted mono">{l.biz_no}</div>
                      </div>
                      <span className="mono" style={{ fontWeight: 700, color: l.change_amount >= 0 ? '#059669' : '#e60023' }}>
                        {l.change_amount >= 0 ? `+${l.change_amount}` : l.change_amount}
                      </span>
                    </div>
                  ))
                )
              )}
            </section>
          </div>
        </div>
      ) : (
        <div>
          {/* Admin Controls */}
          <section className="card">
            <div className="card-title">
              <span>运营与答辩控制台</span>
              <span className="pill gray">物理隔离：member / points / inventory / lottery 4 个独立 .db</span>
            </div>
            <div style={{ display: 'flex', flexWrap: 'wrap', gap: 16, alignItems: 'center' }}>
              <div>
                <div className="small muted" style={{ marginBottom: 6 }}>R5 耗尽策略切换</div>
                <div className="btn-group">
                  {['B', 'A', 'C'].map((s) => (
                    <button
                      key={s}
                      className={`btn secondary ${pool?.strategy === s ? 'active' : ''}`}
                      onClick={() => switchStrategy(s)}
                    >
                      策略 {s}{s === 'B' ? ' (默认透明)' : ''}
                    </button>
                  ))}
                </div>
              </div>
              <div>
                <div className="small muted" style={{ marginBottom: 6 }}>活动与故障演练</div>
                <div className="btn-group">
                  <button className={`btn secondary ${pool?.activity_status === 'STOPPED' ? 'active' : ''}`} onClick={toggleActivity}>
                    {pool?.activity_status === 'OPEN' ? '停止活动' : '恢复活动'}
                  </button>
                  <button className={`btn secondary ${pool?.inject_fault ? 'active' : ''}`} onClick={toggleFault}>
                    {pool?.inject_fault ? '关闭故障注入' : '注入库存故障 (R4)'}
                  </button>
                  <button className="btn secondary" onClick={handleReset}>重置全部演示库</button>
                </div>
              </div>
            </div>
          </section>

          <div className="grid">
            {/* Live Stock Panel */}
            <section className="card">
              <div className="card-title">
                <span>实时库存监控（inventory.db）</span>
                <button className="btn secondary sm" onClick={() => loadPool()}>刷新</button>
              </div>
              {(pool?.prizes || []).filter((p) => p.is_physical).map((p) => {
                const pct = p.total_stock > 0 ? (p.stock / p.total_stock) * 100 : 0
                return (
                  <div key={p.prize_id} style={{ marginBottom: 12 }}>
                    <div style={{ display: 'flex', justifyContent: 'space-between', fontSize: 13 }}>
                      <strong>{p.tier} · {p.name}</strong>
                      <span className="mono">{p.stock} / {p.total_stock}</span>
                    </div>
                    <div className="bar-track">
                      <div className={`bar-fill ${p.sold_out ? 'muted' : ''}`} style={{ width: `${pct}%` }} />
                    </div>
                  </div>
                )
              })}
            </section>

            {/* 4-Way Reconciliation */}
            <section className="card">
              <div className="card-title">
                <span>四方实时对账核验</span>
                <div className="btn-group">
                  {reconcile && (
                    <span className={`pill ${reconcile.ok ? 'green' : 'red'}`}>
                      {reconcile.ok ? '全部平衡 PASS' : '存在差异 FAIL'}
                    </span>
                  )}
                  <button className="btn secondary sm" onClick={loadReconcile}>重新核对</button>
                </div>
              </div>
              {(reconcile?.checks || []).map((c, idx) => (
                <div className="list-item" key={idx}>
                  <div>
                    <div style={{ fontWeight: 600 }}>{c.name}</div>
                    <div className="small muted mono">{c.detail}</div>
                  </div>
                  <span className={`pill ${c.pass ? 'green' : 'red'}`}>{c.pass ? 'PASS' : 'FAIL'}</span>
                </div>
              ))}
            </section>
          </div>

          {/* Real Backend Chi-Square Probability Verification */}
          <section className="card">
            <div className="card-title">
              <span>4.4 无库存上限概率自动化检验（真实 Go 后端 χ² 卡方拟合优度）</span>
              <div className="btn-group">
                <button className="btn" disabled={chiLoading} onClick={() => runChiSquare(100000)}>
                  {chiLoading ? '正在抽样计算...' : '运行 100,000 次检验'}
                </button>
              </div>
            </div>
            <p className="small muted" style={{ marginTop: 0 }}>
              测试原则：将纯概率抽取器 <code>lottery.PickPrize</code> 与库存扣减解耦（无限库存），使用万分比整数权重 100/500/2000/7400 抽样，自由度 df=3、置信度 99%（α=0.01）临界值 <strong>11.345</strong>。
            </p>
            {chi2 && (
              <div>
                <div style={{ display: 'flex', flexWrap: 'wrap', gap: 10, alignItems: 'center', marginBottom: 14 }}>
                  <span className={`pill ${chi2.pass ? 'green' : 'red'}`}>
                    {chi2.pass ? 'PASS 分布符合理论概率' : 'FAIL 存在显著偏差'}
                  </span>
                  <span className="mono small">
                    样本量 N={chi2.samples} · χ² = <strong>{chi2.chi2.toFixed(4)}</strong>（临界值 {chi2.critical_value}）
                  </span>
                </div>
                {chi2.rows.map((r) => {
                  const maxVal = Math.max(r.expected, r.observed, 1) * 1.05
                  return (
                    <div className="chi-row" key={r.prize_id}>
                      <div style={{ display: 'flex', justifyContent: 'space-between', fontSize: 13 }}>
                        <strong>{r.tier}（配置 {r.config_pct}%）</strong>
                        <span className="mono small muted">偏差贡献 {r.chi2_contrib.toFixed(3)}</span>
                      </div>
                      <div className="chi-bars">
                        <div className="chi-bar-line">
                          <span className="chi-bar-label">理论</span>
                          <div className="chi-bar-bg">
                            <div className="bar-fill blue" style={{ width: `${(r.expected / maxVal) * 100}%` }} />
                          </div>
                          <span className="chi-bar-val mono">{r.expected.toFixed(0)} ({r.config_pct.toFixed(2)}%)</span>
                        </div>
                        <div className="chi-bar-line">
                          <span className="chi-bar-label">实际</span>
                          <div className="chi-bar-bg">
                            <div className="bar-fill green" style={{ width: `${(r.observed / maxVal) * 100}%` }} />
                          </div>
                          <span className="chi-bar-val mono">{r.observed} ({r.observed_pct.toFixed(2)}%)</span>
                        </div>
                      </div>
                    </div>
                  )
                })}
              </div>
            )}
          </section>
        </div>
      )}
    </div>
  )
}
