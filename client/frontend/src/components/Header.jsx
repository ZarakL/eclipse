import React from 'react'
import { Minus, Square, X, Wifi, WifiOff, Cookie, AlertTriangle, CheckCircle } from 'lucide-react'
import { WindowMinimise, WindowToggleMaximise, Quit, EventsOn, EventsOff } from '../../wailsjs/runtime/runtime'
import { useCookieStats } from '../contexts/CookieContext'
import { ConsoleToggleIcon } from './ConsolePane'

function Header({ currentPage, serverConnected }) {
  const cookieStats = useCookieStats()
  const [time, setTime] = React.useState(new Date())
  // License revalidation warning — backend emits on transient Railway failures.
  // Non-destructive: tasks/harvesters keep running while this is active.
  const [licenseWarning, setLicenseWarning] = React.useState(null)
  // License restored — backend emits when backgroundLicenseProbe reconnects
  // after a hard disconnect. Auto-dismisses after 10 seconds.
  const [licenseRestored, setLicenseRestored] = React.useState(null)

  React.useEffect(() => {
    const timer = setInterval(() => setTime(new Date()), 1000)
    return () => clearInterval(timer)
  }, [])

  React.useEffect(() => {
    const onWarning = (data) => {
      setLicenseWarning({
        count: data?.count || 0,
        max: data?.max || 3,
        message: data?.message || 'Revalidation issue',
      })
    }
    const onClear = () => setLicenseWarning(null)
    const onRestored = (data) => {
      // Reconnected — drop any stale warning badge and show the green toast.
      setLicenseWarning(null)
      setLicenseRestored({
        message: data?.message || 'License reconnected',
      })
      // Auto-clear after 10 seconds.
      setTimeout(() => setLicenseRestored(null), 10000)
    }
    EventsOn('license:warning', onWarning)
    EventsOn('license:warning:clear', onClear)
    EventsOn('license:restored', onRestored)
    return () => {
      EventsOff('license:warning')
      EventsOff('license:warning:clear')
      EventsOff('license:restored')
    }
  }, [])

  const formatTime = (date) => {
    return date.toLocaleTimeString('en-US', {
      hour: '2-digit',
      minute: '2-digit',
      second: '2-digit',
      hour12: true
    })
  }

  return (
    <header
      className="h-12 flex items-center justify-between px-4"
      style={{
        background: 'var(--color-surface)',
        borderBottom: '1px solid var(--color-border)',
        '--wails-draggable': 'drag',
      }}
    >
      {/* Left — Page Title + Time */}
      <div className="flex items-center gap-4" style={{ '--wails-draggable': 'no-drag' }}>
        <h2 className="text-sm font-semibold text-eclipse-text capitalize tracking-tight">{currentPage}</h2>
        <span className="font-mono text-[0.6875rem] text-eclipse-text-dim px-2 py-0.5 bg-eclipse-bg-card rounded border border-eclipse-border">
          {formatTime(time)}
        </span>
      </div>

      {/* Right — Cookies + Connection Status + Window Controls */}
      <div className="flex items-center gap-3" style={{ '--wails-draggable': 'no-drag' }}>
        {/* Cookie Counter */}
        <div className="flex items-center gap-1.5 px-2 py-0.5">
          <Cookie className="w-3.5 h-3.5 text-eclipse-purple" strokeWidth={2} />
          <span className="text-[0.6875rem] font-semibold text-eclipse-text transition-all duration-300">{cookieStats.total}</span>
        </div>

        {/* License Revalidation Warning — only shown when Railway revalidation is flaking */}
        {licenseWarning && (
          <>
            <div className="w-px h-4 bg-eclipse-border" />
            <div
              className="flex items-center gap-1.5 px-2 py-0.5 rounded border border-amber-400/30 bg-amber-400/10"
              title={licenseWarning.message}
            >
              <AlertTriangle className="w-3.5 h-3.5 text-amber-400" strokeWidth={2} />
              <span className="text-[0.6875rem] font-medium text-amber-300">
                License revalidation {licenseWarning.count > 0 ? `(${licenseWarning.count}/${licenseWarning.max}) ` : ''}— retrying
              </span>
            </div>
          </>
        )}

        {/* License Restored — auto-dismisses after 10s, shown when the background probe reconnects */}
        {licenseRestored && (
          <>
            <div className="w-px h-4 bg-eclipse-border" />
            <div
              className="flex items-center gap-1.5 px-2 py-0.5 rounded border border-emerald-400/30 bg-emerald-400/10"
              title={licenseRestored.message}
            >
              <CheckCircle className="w-3.5 h-3.5 text-emerald-400" strokeWidth={2} />
              <span className="text-[0.6875rem] font-medium text-emerald-300">
                License reconnected — tasks stopped
              </span>
            </div>
          </>
        )}

        {/* Divider */}
        <div className="w-px h-4 bg-eclipse-border" />

        {/* Connection Status */}
        {serverConnected ? (
          <div className="flex items-center gap-1.5 px-2 py-0.5">
            <div className="w-1.5 h-1.5 bg-eclipse-success rounded-full animate-pulse" />
            <span className="text-eclipse-success text-[0.6875rem] font-medium">Connected</span>
          </div>
        ) : (
          <div className="flex items-center gap-1.5 px-2 py-0.5">
            <div className="w-1.5 h-1.5 bg-eclipse-error rounded-full" />
            <span className="text-eclipse-error text-[0.6875rem] font-medium">Disconnected</span>
          </div>
        )}

        {/* Divider */}
        <div className="w-px h-4 bg-eclipse-border" />

        {/* Console toggle — only renders when console pane is fully hidden */}
        <ConsoleToggleIcon />

        {/* Window Controls */}
        <div className="flex items-center">
          <button
            onClick={() => WindowMinimise()}
            className="w-8 h-8 flex items-center justify-center rounded hover:bg-eclipse-bg-card text-eclipse-text-secondary hover:text-eclipse-text transition-colors"
            title="Minimize"
          >
            <Minus className="w-3.5 h-3.5" />
          </button>
          <button
            onClick={() => WindowToggleMaximise()}
            className="w-8 h-8 flex items-center justify-center rounded hover:bg-eclipse-bg-card text-eclipse-text-secondary hover:text-eclipse-text transition-colors"
            title="Maximize"
          >
            <Square className="w-3 h-3" />
          </button>
          <button
            onClick={() => Quit()}
            className="w-8 h-8 flex items-center justify-center rounded hover:bg-red-500/20 text-eclipse-text-secondary hover:text-red-400 transition-colors"
            title="Close"
          >
            <X className="w-3.5 h-3.5" />
          </button>
        </div>
      </div>
    </header>
  )
}

export default Header
