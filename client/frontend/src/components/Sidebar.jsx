import React, { useState, useEffect } from 'react'
import { GetAppVersion } from '../../wailsjs/go/main/App'

function EclipseIcon({ size = 28 }) {
  return (
    <svg width={size} height={size} viewBox="0 0 100 100" overflow="visible" className="shrink-0">
      <defs>
        <radialGradient id="siChrome" cx="50%" cy="50%" r="50%">
          <stop offset="58%" stopColor="transparent" />
          <stop offset="63%" stopColor="#fff" stopOpacity="0.8" />
          <stop offset="66%" stopColor="var(--color-accent-light)" stopOpacity="0.55" />
          <stop offset="70%" stopColor="var(--color-accent)" stopOpacity="0.2" />
          <stop offset="78%" stopColor="transparent" />
        </radialGradient>
        <radialGradient id="siMid" cx="50%" cy="50%" r="50%">
          <stop offset="50%" stopColor="transparent" />
          <stop offset="64%" stopColor="var(--color-accent)" stopOpacity="0.2" />
          <stop offset="80%" stopColor="var(--color-accent-dark)" stopOpacity="0.06" />
          <stop offset="100%" stopColor="transparent" />
        </radialGradient>
        <radialGradient id="siLobe" cx="72%" cy="30%" r="35%">
          <stop offset="0%" stopColor="#fff" stopOpacity="0.2" />
          <stop offset="35%" stopColor="var(--color-accent-light)" stopOpacity="0.1" />
          <stop offset="100%" stopColor="transparent" />
        </radialGradient>
        <filter id="siGlow" x="-40%" y="-40%" width="180%" height="180%">
          <feGaussianBlur stdDeviation="2" result="blur" />
          <feMerge><feMergeNode in="blur" /><feMergeNode in="SourceGraphic" /></feMerge>
        </filter>
        <filter id="siDiamond" x="-100%" y="-100%" width="300%" height="300%">
          <feGaussianBlur stdDeviation="2.5" />
        </filter>
      </defs>

      <circle cx="50" cy="50" r="46" fill="url(#siMid)" className="eclipse-corona" filter="url(#siGlow)" />
      <circle cx="50" cy="50" r="44" fill="url(#siLobe)" className="eclipse-corona" />
      <circle cx="50" cy="50" r="36" fill="url(#siChrome)" filter="url(#siGlow)" className="eclipse-corona" />
      <circle cx="50" cy="50" r="32" fill="none" stroke="#fff" strokeWidth="0.5" opacity="0.35" />
      <circle cx="50" cy="50" r="32" fill="none" stroke="var(--color-accent-light)" strokeWidth="0.8" opacity="0.25" className="eclipse-corona" />
      <circle cx="50" cy="50" r="31" fill="var(--color-surface)" />

      <circle cx="75" cy="32" r="3.5" fill="var(--color-accent-light)" opacity="0.5" filter="url(#siDiamond)" className="eclipse-corona" />
      <circle cx="75" cy="32" r="1.5" fill="#fff" opacity="0.7" filter="url(#siDiamond)" className="eclipse-corona" />
      <circle cx="75" cy="32" r="0.6" fill="#fff" opacity="1" />
    </svg>
  )
}

function Sidebar({ navigation, currentPage, setCurrentPage }) {
  const [version, setVersion] = useState('')

  useEffect(() => {
    GetAppVersion().then(v => setVersion(v || 'dev')).catch(() => setVersion('dev'))
  }, [])

  return (
    <aside
      className="flex flex-col h-screen shrink-0 overflow-y-auto"
      style={{
        width: '220px',
        background: 'var(--color-surface)',
        borderRight: '1px solid var(--color-border)',
      }}
    >
      {/* Logo / Branding — h-12 to match header */}
      <div
        className="h-12 flex items-center gap-3 px-4 shrink-0"
        style={{ borderBottom: '1px solid var(--color-border)', '--wails-draggable': 'drag' }}
      >
        <EclipseIcon size={30} />
        <span className="text-[0.9375rem] font-semibold text-eclipse-text tracking-tight">Eclipse</span>
      </div>

      {/* Navigation */}
      <nav className="flex-1 py-3 px-2.5 space-y-0.5">
        {navigation.map((item) => {
          const Icon = item.icon
          const isActive = currentPage === item.id
          return (
            <button
              key={item.id}
              onClick={() => setCurrentPage(item.id)}
              className="group relative w-full flex items-center gap-2.5 rounded-md text-left transition-colors duration-150"
              style={{
                padding: '0.5rem 0.875rem',
                background: isActive ? 'var(--color-accent-subtle)' : 'transparent',
                borderLeft: 'none',
                color: isActive ? 'var(--color-accent)' : 'var(--color-text-muted)',
                fontSize: '0.8125rem',
                fontWeight: isActive ? 500 : 400,
              }}
              onMouseEnter={(e) => {
                if (!isActive) e.currentTarget.style.background = 'var(--color-surface-raised)'
              }}
              onMouseLeave={(e) => {
                if (!isActive) e.currentTarget.style.background = 'transparent'
              }}
              title={item.name}
            >
              <Icon className="w-[18px] h-[18px] shrink-0" strokeWidth={isActive ? 2 : 1.5} />
              <span>{item.name}</span>
            </button>
          )
        })}
      </nav>

      {/* Footer — Version */}
      <div
        className="px-4 py-3 flex items-center justify-between"
        style={{ borderTop: '1px solid var(--color-border)' }}
      >
        <span className="font-mono text-[0.625rem] text-eclipse-text-dim tracking-wide uppercase">
          {version ? `v${version}` : ''}
        </span>
      </div>
    </aside>
  )
}

export default Sidebar
