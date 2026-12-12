import React, {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
} from 'react'
import {
  Check,
  ChevronDown,
  ChevronUp,
  Copy,
  Info,
  Minus,
  Pause,
  Play,
  Search,
  Terminal,
  X,
  AlertTriangle,
  XCircle,
} from 'lucide-react'
import { EventsOn, EventsOff } from '../../wailsjs/runtime/runtime'

// GetRecentLogs is bound at runtime by Wails (see app.go). We access it via
// window.go rather than a static import so a Vite-only build (no `wails dev`
// codegen step) still succeeds — the binding attaches the moment Wails wires
// up the window.go bridge at runtime.
const callGetRecentLogs = async (limit) => {
  const fn = window?.go?.main?.App?.GetRecentLogs
  if (typeof fn !== 'function') return []
  try { return await fn(limit) } catch { return [] }
}

// ============================================================================
// Mode context — shared between Header (toggle icon) and ConsolePane itself.
// ============================================================================

const MODES = ['hidden', 'strip', 'full']
const ConsoleModeContext = createContext(null)

export function ConsoleProvider({ children }) {
  const [mode, _setMode] = useState(() => {
    const saved = localStorage.getItem('eclipse_console_mode')
    return MODES.includes(saved) ? saved : 'strip'
  })
  const setMode = useCallback((next) => {
    if (!MODES.includes(next)) return
    _setMode(next)
    try { localStorage.setItem('eclipse_console_mode', next) } catch {}
  }, [])
  const value = useMemo(() => ({ mode, setMode }), [mode, setMode])
  return (
    <ConsoleModeContext.Provider value={value}>
      {children}
    </ConsoleModeContext.Provider>
  )
}

export function useConsoleMode() {
  const ctx = useContext(ConsoleModeContext)
  if (!ctx) {
    // Fallback so components outside the provider (unlikely) still render.
    return { mode: 'strip', setMode: () => {} }
  }
  return ctx
}

// ============================================================================
// Ring-style line store. Capped at MAX_LINES; oldest evicted on append.
// ============================================================================

const MAX_LINES = 5000

function detectLevel(text) {
  // Backend already sets level; this is only used if the payload is missing
  // one (shouldn't happen in practice).
  if (!text) return 'info'
  if (/(❌|💥|panic:|fatal error:|\berror\b|error:|failed)/i.test(text)) return 'error'
  if (/(⚠️|⚠|\bwarn(ing)?\b)/i.test(text)) return 'warn'
  return 'info'
}

function formatTs(ms) {
  const d = new Date(ms)
  const hh = String(d.getHours()).padStart(2, '0')
  const mm = String(d.getMinutes()).padStart(2, '0')
  const ss = String(d.getSeconds()).padStart(2, '0')
  return `${hh}:${mm}:${ss}`
}

// Minimal ANSI escape stripper. We don't render colors — keeps rendering
// cheap under heavy log bursts — but we drop the escape codes so terminal
// output doesn't show garbage like "\x1b[32m".
function stripAnsi(text) {
  if (!text) return ''
  // eslint-disable-next-line no-control-regex
  return text.replace(/\x1b\[[0-9;?]*[A-Za-z]/g, '')
}

// ============================================================================
// ConsolePane — the actual drop-down component.
// ============================================================================

const STRIP_LINE_HEIGHT = 22 // px per line in strip mode
const STRIP_DEFAULT_LINES = 2
const STRIP_MAX_LINES = 8
const FULL_DEFAULT_PX = 380
const FULL_MIN_PX = 160
const FULL_MAX_PX = 900

export function ConsolePane() {
  const { mode, setMode } = useConsoleMode()

  const [lines, setLines] = useState([])
  const [paused, setPaused] = useState(false)
  const [pausedSnapshot, setPausedSnapshot] = useState(null)
  const [search, setSearch] = useState('')
  const [autoScroll, setAutoScroll] = useState(true)
  const [stripLines, setStripLines] = useState(() => {
    const v = parseInt(localStorage.getItem('eclipse_console_strip_lines') || '', 10)
    return Number.isFinite(v) && v >= 1 && v <= STRIP_MAX_LINES ? v : STRIP_DEFAULT_LINES
  })
  const [fullHeight, setFullHeight] = useState(() => {
    const v = parseInt(localStorage.getItem('eclipse_console_full_height') || '', 10)
    return Number.isFinite(v) && v >= FULL_MIN_PX && v <= FULL_MAX_PX ? v : FULL_DEFAULT_PX
  })

  // Backfill on first mount. Then subscribe to live events.
  useEffect(() => {
    let mounted = true
    ;(async () => {
      try {
        const recent = await callGetRecentLogs(1500)
        if (!mounted || !Array.isArray(recent)) return
        const normalized = recent.map((l) => ({
          seq: l.seq,
          timeMs: l.timeMs,
          stream: l.stream || 'stdout',
          level: l.level || detectLevel(l.text),
          text: stripAnsi(l.text || ''),
        }))
        setLines(normalized.slice(-MAX_LINES))
      } catch (e) {
        // Binding may not be available yet (very early in app boot); ignore.
      }
    })()

    const onBatch = (batch) => {
      if (!Array.isArray(batch) || batch.length === 0) return
      setLines((prev) => {
        const merged = prev.concat(
          batch.map((l) => ({
            seq: l.seq,
            timeMs: l.timeMs,
            stream: l.stream || 'stdout',
            level: l.level || detectLevel(l.text),
            text: stripAnsi(l.text || ''),
          })),
        )
        if (merged.length > MAX_LINES) {
          return merged.slice(merged.length - MAX_LINES)
        }
        return merged
      })
    }
    EventsOn('console:lines', onBatch)
    return () => {
      mounted = false
      EventsOff('console:lines')
    }
  }, [])

  // When the user pauses, snapshot the current buffer so the view freezes.
  // New lines keep arriving into `lines`, but we render pausedSnapshot until resume.
  useEffect(() => {
    if (paused) {
      setPausedSnapshot(lines)
    } else {
      setPausedSnapshot(null)
      // Returning to live — force-scroll to bottom on next paint.
      setAutoScroll(true)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [paused])

  // Derived: which lines we actually render.
  const displayLines = useMemo(() => {
    const source = paused && pausedSnapshot ? pausedSnapshot : lines
    if (!search) return source
    const q = search.toLowerCase()
    return source.filter((l) => l.text.toLowerCase().includes(q))
  }, [lines, paused, pausedSnapshot, search])

  const stripTailLines = useMemo(
    () => lines.slice(-stripLines),
    [lines, stripLines],
  )

  // Auto-scroll management for full mode.
  const scrollRef = useRef(null)
  useEffect(() => {
    if (mode !== 'full') return
    if (!autoScroll || paused) return
    const el = scrollRef.current
    if (!el) return
    el.scrollTop = el.scrollHeight
  }, [displayLines, mode, autoScroll, paused])

  const onScroll = () => {
    const el = scrollRef.current
    if (!el) return
    const distFromBottom = el.scrollHeight - el.scrollTop - el.clientHeight
    // Pin autoScroll on when user is within 16px of bottom.
    setAutoScroll(distFromBottom < 16)
  }

  // Drag-to-resize for full mode (bottom edge).
  const dragStateRef = useRef(null)
  const onResizeStart = (e) => {
    e.preventDefault()
    dragStateRef.current = { startY: e.clientY, startH: fullHeight }
    const onMove = (ev) => {
      const s = dragStateRef.current
      if (!s) return
      const next = Math.max(
        FULL_MIN_PX,
        Math.min(FULL_MAX_PX, s.startH + (ev.clientY - s.startY)),
      )
      setFullHeight(next)
    }
    const onUp = () => {
      dragStateRef.current = null
      window.removeEventListener('mousemove', onMove)
      window.removeEventListener('mouseup', onUp)
      try { localStorage.setItem('eclipse_console_full_height', String(fullHeight)) } catch {}
    }
    window.addEventListener('mousemove', onMove)
    window.addEventListener('mouseup', onUp)
  }

  // Drag-to-resize for strip mode. Each 22px = +1 line.
  const onStripResizeStart = (e) => {
    e.preventDefault()
    const start = { y: e.clientY, base: stripLines }
    const onMove = (ev) => {
      const delta = Math.round((ev.clientY - start.y) / STRIP_LINE_HEIGHT)
      const next = Math.max(1, Math.min(STRIP_MAX_LINES, start.base + delta))
      setStripLines(next)
    }
    const onUp = () => {
      window.removeEventListener('mousemove', onMove)
      window.removeEventListener('mouseup', onUp)
      try { localStorage.setItem('eclipse_console_strip_lines', String(stripLines)) } catch {}
    }
    window.addEventListener('mousemove', onMove)
    window.addEventListener('mouseup', onUp)
  }

  // Transient "copied!" state on the Copy button so the click gives visual
  // feedback (WebView2 + navigator.clipboard succeeds silently otherwise).
  const [copyState, setCopyState] = useState('idle') // idle | ok | err
  const copyTimerRef = useRef(null)
  const flashCopyState = (next) => {
    setCopyState(next)
    if (copyTimerRef.current) clearTimeout(copyTimerRef.current)
    copyTimerRef.current = setTimeout(() => setCopyState('idle'), 1400)
  }

  const copyAll = async () => {
    // Respect the active filter — copy what the user is actually looking at.
    const text = displayLines
      .map((l) => `${formatTs(l.timeMs)}  ${l.text}`)
      .join('\n')
    if (!text) {
      flashCopyState('err')
      return
    }

    // Try the modern API first.
    try {
      if (navigator.clipboard && navigator.clipboard.writeText) {
        await navigator.clipboard.writeText(text)
        flashCopyState('ok')
        return
      }
    } catch (e) {
      // Fall through to the textarea fallback.
    }

    // Fallback for WebView2 contexts where clipboard API is gated.
    try {
      const ta = document.createElement('textarea')
      ta.value = text
      ta.style.position = 'fixed'
      ta.style.left = '-9999px'
      document.body.appendChild(ta)
      ta.focus()
      ta.select()
      const ok = document.execCommand('copy')
      document.body.removeChild(ta)
      flashCopyState(ok ? 'ok' : 'err')
    } catch (e) {
      flashCopyState('err')
    }
  }

  if (mode === 'hidden') return null

  if (mode === 'strip') {
    return (
      <div className="console-pane-strip" style={{
        background: 'var(--color-bg)',
        borderBottom: '1px solid var(--color-border)',
        fontFamily: 'ui-monospace, SFMono-Regular, "SF Mono", Menlo, Consolas, monospace',
        fontSize: '11px',
        lineHeight: `${STRIP_LINE_HEIGHT}px`,
        color: 'var(--color-text)',
        position: 'relative',
      }}>
        <div style={{ display: 'flex', alignItems: 'stretch' }}>
          {/* Left: expand / hide controls */}
          <div style={{
            display: 'flex',
            alignItems: 'center',
            padding: '0 8px',
            gap: 2,
            borderRight: '1px solid var(--color-border)',
          }}>
            <button
              onClick={() => setMode('full')}
              title="Expand console"
              style={btnStyle}
            >
              <ChevronDown size={12} />
            </button>
            <button
              onClick={() => setMode('hidden')}
              title="Hide console"
              style={btnStyle}
            >
              <X size={12} />
            </button>
          </div>

          {/* Middle: most-recent lines */}
          <div style={{ flex: 1, minWidth: 0, padding: '0 10px' }}>
            {stripTailLines.length === 0 ? (
              <div style={{ opacity: 0.35, lineHeight: `${STRIP_LINE_HEIGHT}px` }}>
                <Terminal size={10} style={{ display: 'inline-block', marginRight: 6, verticalAlign: '-1px' }} />
                awaiting output…
              </div>
            ) : (
              stripTailLines.map((l) => (
                <StripLine key={l.seq} line={l} />
              ))
            )}
          </div>
        </div>

        {/* Drag handle at bottom edge to add more strip lines */}
        <div
          onMouseDown={onStripResizeStart}
          title="Drag to show more lines"
          style={{
            position: 'absolute',
            left: 0,
            right: 0,
            bottom: 0,
            height: 3,
            cursor: 'ns-resize',
            background: 'transparent',
          }}
        />
      </div>
    )
  }

  // Full mode — GUI-native dark theme (matches the strip above and the rest
  // of the app). No green-terminal styling; just a bigger, scrollable version
  // of the strip's look.
  return (
    <div style={{
      background: 'var(--color-bg)',
      borderBottom: '1px solid var(--color-border)',
      color: 'var(--color-text)',
      fontFamily: 'ui-monospace, SFMono-Regular, "SF Mono", Menlo, Consolas, monospace',
      fontSize: '12px',
      position: 'relative',
    }}>
      {/* Top bar: controls */}
      <div style={{
        display: 'flex',
        alignItems: 'center',
        gap: 8,
        padding: '6px 10px',
        borderBottom: '1px solid var(--color-border)',
        background: 'var(--color-surface)',
      }}>
        <Terminal size={13} style={{ color: 'var(--color-accent-light)' }} />
        <span style={{
          color: 'var(--color-text)',
          fontWeight: 600,
          letterSpacing: '0.05em',
          fontSize: 11,
        }}>
          CONSOLE
        </span>
        <span style={{ color: 'var(--color-text-muted)', fontSize: 10 }}>
          {displayLines.length} line{displayLines.length === 1 ? '' : 's'}
          {paused && ' · PAUSED'}
          {!autoScroll && !paused && ' · scroll-locked'}
        </span>

        <div style={{ flex: 1 }} />

        {/* Search */}
        <div style={{
          display: 'flex',
          alignItems: 'center',
          gap: 4,
          padding: '2px 6px',
          background: 'var(--color-bg)',
          border: '1px solid var(--color-border)',
          borderRadius: 3,
        }}>
          <Search size={11} style={{ color: 'var(--color-text-muted)' }} />
          <input
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder="filter…"
            style={{
              background: 'transparent',
              border: 'none',
              outline: 'none',
              color: 'var(--color-text)',
              fontSize: 11,
              width: 160,
              fontFamily: 'inherit',
            }}
          />
          {search && (
            <button onClick={() => setSearch('')} style={{ ...btnStyle, padding: 2 }} title="Clear filter">
              <X size={10} />
            </button>
          )}
        </div>

        {/* Pause / Resume */}
        <button
          onClick={() => setPaused((p) => !p)}
          title={paused ? 'Resume (jump to live)' : 'Pause'}
          style={{
            ...btnStyle,
            padding: '4px 8px',
            background: paused ? 'rgba(245, 158, 11, 0.15)' : 'var(--color-accent-subtle)',
            border: `1px solid ${paused ? 'rgba(245, 158, 11, 0.35)' : 'var(--color-accent-border)'}`,
            color: paused ? '#fbbf24' : 'var(--color-accent-light)',
            display: 'flex',
            alignItems: 'center',
            gap: 4,
            borderRadius: 3,
            fontSize: 10,
            fontWeight: 600,
            letterSpacing: '0.05em',
          }}
        >
          {paused ? <Play size={10} /> : <Pause size={10} />}
          {paused ? 'RESUME' : 'PAUSE'}
        </button>

        {/* Copy */}
        <button
          onClick={copyAll}
          title={
            copyState === 'ok'
              ? `Copied ${displayLines.length} line${displayLines.length === 1 ? '' : 's'}`
              : copyState === 'err'
              ? 'Copy failed'
              : 'Copy visible lines'
          }
          style={{
            ...btnStyle,
            padding: '4px 8px',
            display: 'flex',
            alignItems: 'center',
            gap: 4,
            fontSize: 10,
            fontWeight: 600,
            letterSpacing: '0.05em',
            color:
              copyState === 'ok'
                ? 'var(--color-accent-light)'
                : copyState === 'err'
                ? '#f87171'
                : 'var(--color-text-muted)',
            background: copyState === 'ok' ? 'var(--color-accent-subtle)' : 'transparent',
            border: `1px solid ${copyState === 'ok' ? 'var(--color-accent-border)' : 'transparent'}`,
            borderRadius: 3,
            transition: 'color 120ms, background 120ms, border-color 120ms',
          }}
        >
          {copyState === 'ok' ? <Check size={12} /> : <Copy size={12} />}
          {copyState === 'ok' ? 'COPIED' : copyState === 'err' ? 'FAILED' : null}
        </button>

        <div style={{ width: 1, height: 14, background: 'var(--color-border)' }} />

        {/* Collapse to strip */}
        <button onClick={() => setMode('strip')} title="Collapse to strip" style={btnStyle}>
          <ChevronUp size={12} />
        </button>

        {/* Hide */}
        <button onClick={() => setMode('hidden')} title="Hide console" style={btnStyle}>
          <X size={12} />
        </button>
      </div>

      {/* Scrolling content */}
      <div
        ref={scrollRef}
        onScroll={onScroll}
        style={{
          height: fullHeight,
          overflowY: 'auto',
          padding: '6px 0',
          background: 'var(--color-bg)',
        }}
      >
        {displayLines.length === 0 ? (
          <div style={{ padding: 16, color: 'var(--color-text-faint)' }}>
            {search ? 'no lines match filter' : 'awaiting output…'}
          </div>
        ) : (
          displayLines.map((l) => (
            <FullLine key={l.seq} line={l} />
          ))
        )}
      </div>

      {/* Bottom resize handle */}
      <div
        onMouseDown={onResizeStart}
        title="Drag to resize"
        style={{
          position: 'absolute',
          left: 0,
          right: 0,
          bottom: 0,
          height: 4,
          cursor: 'ns-resize',
          background: 'linear-gradient(180deg, transparent 0%, rgba(56, 213, 109, 0.25) 100%)',
        }}
      />
    </div>
  )
}

// ============================================================================
// Line sub-components.
// ============================================================================

const LevelIcon = ({ level, size = 10 }) => {
  if (level === 'error') return <XCircle size={size} style={{ color: '#f87171' }} />
  if (level === 'warn') return <AlertTriangle size={size} style={{ color: '#fbbf24' }} />
  return <Info size={size} style={{ color: '#60a5fa' }} />
}

function StripLine({ line }) {
  return (
    <div
      className="console-line-fade"
      style={{
        display: 'flex',
        alignItems: 'center',
        gap: 6,
        height: STRIP_LINE_HEIGHT,
        whiteSpace: 'nowrap',
        overflow: 'hidden',
        textOverflow: 'ellipsis',
      }}
    >
      <span style={{ color: '#fbbf24', flexShrink: 0 }}>
        [{formatTs(line.timeMs)}]
      </span>
      <span style={{ flexShrink: 0, display: 'flex', alignItems: 'center' }}>
        <LevelIcon level={line.level} size={11} />
      </span>
      <span style={{
        color: line.stream === 'stderr' ? '#fca5a5' : '#e5e7eb',
        overflow: 'hidden',
        textOverflow: 'ellipsis',
      }}>
        {line.text}
      </span>
    </div>
  )
}

function FullLine({ line }) {
  // Text color matches the strip's palette — amber timestamp handled
  // separately; body text stays white by default and only deviates on
  // warn/error so important lines stand out without turning the whole
  // pane into a rainbow.
  const bodyColor =
    line.level === 'error'
      ? '#f87171'
      : line.level === 'warn'
      ? '#fbbf24'
      : line.stream === 'stderr'
      ? '#fca5a5'
      : 'var(--color-text)'

  return (
    <div
      className="console-line-fade"
      style={{
        display: 'flex',
        alignItems: 'flex-start',
        gap: 8,
        padding: '1px 12px',
        whiteSpace: 'pre-wrap',
        wordBreak: 'break-all',
      }}
    >
      <span style={{
        color: '#fbbf24',
        flexShrink: 0,
        fontVariantNumeric: 'tabular-nums',
      }}>
        [{formatTs(line.timeMs)}]
      </span>
      <span style={{ flexShrink: 0, marginTop: 2 }}>
        <LevelIcon level={line.level} size={10} />
      </span>
      <span style={{ color: bodyColor, flex: 1 }}>
        {line.text}
      </span>
    </div>
  )
}

// ============================================================================
// Small header-mounted toggle icon for when the pane is fully hidden.
// ============================================================================

export function ConsoleToggleIcon() {
  const { mode, setMode } = useConsoleMode()
  if (mode !== 'hidden') return null
  return (
    <button
      onClick={() => setMode('strip')}
      title="Show console"
      className="w-8 h-8 flex items-center justify-center rounded hover:bg-eclipse-bg-card text-eclipse-text-secondary hover:text-eclipse-text transition-colors"
      style={{ '--wails-draggable': 'no-drag' }}
    >
      <Terminal className="w-3.5 h-3.5" />
    </button>
  )
}

// ============================================================================
// Shared styles.
// ============================================================================

const btnStyle = {
  background: 'transparent',
  border: 'none',
  color: '#9ca3af',
  cursor: 'pointer',
  padding: 4,
  borderRadius: 3,
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'center',
}
