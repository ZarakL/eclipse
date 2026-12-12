import React, { createContext, useContext, useState, useEffect } from 'react'
import { EventsOn } from '../../wailsjs/runtime/runtime'
import { GetHarvesterStatus } from '../../wailsjs/go/main/App'

const CookieContext = createContext()

// Polling interval for the cookie-count fallback. wails-dev's WebView is
// flaky at delivering EventsEmit broadcasts after HMR — events still fire on
// the Go side but the React listener doesn't always receive them. Polling
// at this cadence guarantees the top-right counter stays in sync regardless.
// In wails-built production it just acts as a cheap belt-and-suspenders.
const POLL_INTERVAL_MS = 1000

export function CookieProvider({ children }) {
  const [cookieStats, setCookieStats] = useState({
    total: 0,
    active: 0,
    expired: 0,
  })

  useEffect(() => {
    let cancelled = false

    // Pull pool stats from the Go side. Used both as the initial fetch and
    // as the periodic refresh tick.
    const refresh = async () => {
      try {
        const result = await GetHarvesterStatus()
        if (cancelled || !result || typeof result !== 'object') return
        setCookieStats((prev) => ({
          total: result.cookieCount ?? prev.total,
          active: result.activeCount ?? result.cookieCount ?? prev.active,
          expired: result.expiredCount ?? prev.expired,
        }))
      } catch (err) {
        console.error('CookieContext: refresh failed:', err)
      }
    }

    // Real-time updates via Wails events. Fast path: when this lands, the UI
    // updates within the same animation frame. If events stop being delivered
    // (HMR, dev-server quirk), the polling loop below picks up the slack.
    const unsubscribe = EventsOn('harvester:cookies_updated', (data) => {
      setCookieStats({
        total: data.cookieCount || 0,
        active: data.activeCount || 0,
        expired: data.expiredCount || 0,
      })
    })

    refresh()
    const interval = setInterval(refresh, POLL_INTERVAL_MS)

    return () => {
      cancelled = true
      clearInterval(interval)
      unsubscribe()
    }
  }, [])

  return <CookieContext.Provider value={cookieStats}>{children}</CookieContext.Provider>
}

export const useCookieStats = () => {
  const context = useContext(CookieContext)
  if (context === undefined) {
    throw new Error('useCookieStats must be used within a CookieProvider')
  }
  return context
}
