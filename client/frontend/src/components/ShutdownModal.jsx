import React from 'react'

function ShutdownModal({ currentStep, totalSteps, message }) {
  return (
    <div className="h-screen w-screen flex flex-col items-center justify-center bg-eclipse-bg">
      <div className="text-center">
        <div className="mb-6 flex justify-center eclipse-intro-hold">
          <svg width={220} height={220} viewBox="0 0 200 200" overflow="visible">
            <defs>
              <radialGradient id="sdChrome" cx="50%" cy="50%" r="50%">
                <stop offset="56%" stopColor="transparent" />
                <stop offset="60%" stopColor="#fff" stopOpacity="0.85" />
                <stop offset="63%" stopColor="var(--color-accent-light)" stopOpacity="0.6" />
                <stop offset="67%" stopColor="var(--color-accent)" stopOpacity="0.25" />
                <stop offset="73%" stopColor="transparent" />
              </radialGradient>
              <radialGradient id="sdMid" cx="50%" cy="50%" r="50%">
                <stop offset="48%" stopColor="transparent" />
                <stop offset="60%" stopColor="var(--color-accent)" stopOpacity="0.22" />
                <stop offset="75%" stopColor="var(--color-accent-dark)" stopOpacity="0.08" />
                <stop offset="100%" stopColor="transparent" />
              </radialGradient>
              <radialGradient id="sdLobe1" cx="70%" cy="30%" r="35%">
                <stop offset="0%" stopColor="#fff" stopOpacity="0.18" />
                <stop offset="30%" stopColor="var(--color-accent-light)" stopOpacity="0.12" />
                <stop offset="100%" stopColor="transparent" />
              </radialGradient>
              <radialGradient id="sdLobe2" cx="28%" cy="68%" r="30%">
                <stop offset="0%" stopColor="var(--color-accent-light)" stopOpacity="0.1" />
                <stop offset="50%" stopColor="var(--color-accent)" stopOpacity="0.04" />
                <stop offset="100%" stopColor="transparent" />
              </radialGradient>
              <filter id="sdGlow" x="-40%" y="-40%" width="180%" height="180%">
                <feGaussianBlur stdDeviation="4" result="blur" />
                <feMerge><feMergeNode in="blur" /><feMergeNode in="SourceGraphic" /></feMerge>
              </filter>
              <filter id="sdSoft" x="-50%" y="-50%" width="200%" height="200%">
                <feGaussianBlur stdDeviation="8" />
              </filter>
              <filter id="sdDiamond" x="-100%" y="-100%" width="300%" height="300%">
                <feGaussianBlur stdDeviation="5" />
              </filter>
            </defs>

            <circle cx="100" cy="100" r="90" fill="url(#sdMid)" filter="url(#sdGlow)" className="eclipse-intro-corona-intense" />
            <circle cx="100" cy="100" r="88" fill="url(#sdLobe1)" className="eclipse-intro-corona-intense" />
            <circle cx="100" cy="100" r="85" fill="url(#sdLobe2)" className="eclipse-corona-ring" />

            <circle cx="100" cy="100" r="68" fill="url(#sdChrome)" filter="url(#sdGlow)" className="eclipse-intro-corona-intense" />
            <circle cx="100" cy="100" r="61.5" fill="none" stroke="#fff" strokeWidth="0.7" opacity="0.4" />
            <circle cx="100" cy="100" r="61.5" fill="none" stroke="var(--color-accent-light)" strokeWidth="1.2" opacity="0.3" />
            <circle cx="100" cy="100" r="60" fill="#0c0c0d" />

            <circle cx="149" cy="70" r="8" fill="var(--color-accent-light)" opacity="0.3" filter="url(#sdDiamond)" className="eclipse-intro-corona-intense" />
            <circle cx="149" cy="70" r="4" fill="#fff" opacity="0.5" filter="url(#sdDiamond)" className="eclipse-intro-corona-intense" />
            <circle cx="149" cy="70" r="1.2" fill="#fff" opacity="0.95" />
          </svg>
        </div>

        <h1 className="text-3xl font-bold text-eclipse-text mb-3 tracking-tight">Eclipse</h1>
        <p className="text-eclipse-text-dim text-sm animate-pulse">{message}</p>
      </div>
    </div>
  )
}

export default ShutdownModal
