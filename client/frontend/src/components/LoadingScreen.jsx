import React, { useState, useEffect, useRef } from 'react'

function LoadingScreen({ message = 'Loading...', isIntro = false }) {
  const [phase, setPhase] = useState(isIntro ? 'approach' : 'idle')
  const [showText, setShowText] = useState(!isIntro)
  const [vibOffset, setVibOffset] = useState({ x: 0, y: 0 })
  const vibRef = useRef(null)
  const startTimeRef = useRef(null)

  useEffect(() => {
    if (!isIntro) return
    const t1 = setTimeout(() => setPhase('vibrate'), 1600)
    const t2 = setTimeout(() => setShowText(true), 2400)
    return () => { clearTimeout(t1); clearTimeout(t2) }
  }, [isIntro])

  // JS-driven vibration with smooth ramp-up
  useEffect(() => {
    if (phase !== 'vibrate') return

    startTimeRef.current = performance.now()

    const animate = (now) => {
      const elapsed = now - startTimeRef.current
      // Ramp from 0 to 1 over 1.2 seconds
      const intensity = Math.min(elapsed / 1200, 1)
      const maxShift = 2.5 * intensity
      setVibOffset({
        x: (Math.random() - 0.5) * 2 * maxShift,
        y: (Math.random() - 0.5) * 2 * maxShift,
      })
      vibRef.current = requestAnimationFrame(animate)
    }

    vibRef.current = requestAnimationFrame(animate)
    return () => { if (vibRef.current) cancelAnimationFrame(vibRef.current) }
  }, [phase])

  const isVibrating = phase === 'vibrate'
  const rays = [0, 45, 90, 135, 180, 225, 270, 315]

  return (
    <div className="h-screen w-screen flex flex-col items-center justify-center bg-eclipse-bg">
      <div className="relative flex flex-col items-center">
        <div
          className={phase === 'approach' ? 'eclipse-intro-approach' : ''}
          style={isVibrating ? { transform: `translate(${vibOffset.x}px, ${vibOffset.y}px)` } : undefined}
        >
          <svg width={320} height={320} viewBox="0 0 200 200" overflow="visible">
            <defs>
              {/* Tight chromosphere — hot white/accent ring at the moon edge */}
              <radialGradient id="lChrome" cx="50%" cy="50%" r="50%">
                <stop offset="56%" stopColor="transparent" />
                <stop offset="60%" stopColor="#fff" stopOpacity="0.85" />
                <stop offset="63%" stopColor="var(--color-accent-light)" stopOpacity="0.6" />
                <stop offset="67%" stopColor="var(--color-accent)" stopOpacity="0.25" />
                <stop offset="73%" stopColor="transparent" />
              </radialGradient>
              {/* Mid corona — soft glow around the ring */}
              <radialGradient id="lMid" cx="50%" cy="50%" r="50%">
                <stop offset="48%" stopColor="transparent" />
                <stop offset="60%" stopColor="var(--color-accent)" stopOpacity="0.22" />
                <stop offset="75%" stopColor="var(--color-accent-dark)" stopOpacity="0.08" />
                <stop offset="100%" stopColor="transparent" />
              </radialGradient>
              {/* Outer haze — very faint, wide */}
              <radialGradient id="lHaze" cx="50%" cy="50%" r="50%">
                <stop offset="40%" stopColor="transparent" />
                <stop offset="65%" stopColor="var(--color-accent)" stopOpacity="0.06" />
                <stop offset="100%" stopColor="transparent" />
              </radialGradient>
              {/* Asymmetric bright lobe — upper right (like prominence) */}
              <radialGradient id="lLobe1" cx="70%" cy="30%" r="35%">
                <stop offset="0%" stopColor="#fff" stopOpacity="0.18" />
                <stop offset="30%" stopColor="var(--color-accent-light)" stopOpacity="0.12" />
                <stop offset="100%" stopColor="transparent" />
              </radialGradient>
              {/* Second lobe — lower left, dimmer */}
              <radialGradient id="lLobe2" cx="28%" cy="68%" r="30%">
                <stop offset="0%" stopColor="var(--color-accent-light)" stopOpacity="0.1" />
                <stop offset="50%" stopColor="var(--color-accent)" stopOpacity="0.04" />
                <stop offset="100%" stopColor="transparent" />
              </radialGradient>
              {/* Third lobe — left side */}
              <radialGradient id="lLobe3" cx="22%" cy="42%" r="28%">
                <stop offset="0%" stopColor="var(--color-accent-light)" stopOpacity="0.08" />
                <stop offset="60%" stopColor="transparent" />
              </radialGradient>
              <filter id="lGlow" x="-40%" y="-40%" width="180%" height="180%">
                <feGaussianBlur stdDeviation="4" result="blur" />
                <feMerge><feMergeNode in="blur" /><feMergeNode in="SourceGraphic" /></feMerge>
              </filter>
              <filter id="lSoftGlow" x="-50%" y="-50%" width="200%" height="200%">
                <feGaussianBlur stdDeviation="8" />
              </filter>
              <filter id="lDiamond" x="-100%" y="-100%" width="300%" height="300%">
                <feGaussianBlur stdDeviation="5" />
              </filter>
            </defs>

            {/* Outermost haze */}
            <circle cx="100" cy="100" r="98" fill="url(#lHaze)" filter="url(#lSoftGlow)"
              className={isVibrating ? 'eclipse-intro-corona-intense' : 'eclipse-corona'} />

            {/* Mid corona glow */}
            <circle cx="100" cy="100" r="90" fill="url(#lMid)" filter="url(#lGlow)"
              className={isVibrating ? 'eclipse-intro-corona-intense' : 'eclipse-corona'} />

            {/* Asymmetric lobes — soft blurred patches that break the symmetry */}
            <circle cx="100" cy="100" r="88" fill="url(#lLobe1)"
              className={isVibrating ? 'eclipse-intro-corona-intense' : 'eclipse-corona'} />
            <circle cx="100" cy="100" r="85" fill="url(#lLobe2)"
              className="eclipse-corona-ring" />
            <circle cx="100" cy="100" r="82" fill="url(#lLobe3)"
              className={isVibrating ? 'eclipse-intro-corona-intense' : 'eclipse-corona'} />


            {/* Chromosphere — the bright inner ring */}
            <circle cx="100" cy="100" r="68" fill="url(#lChrome)" filter="url(#lGlow)"
              className={isVibrating ? 'eclipse-intro-corona-intense' : 'eclipse-corona'} />

            {/* Thin hot edge — white core + accent glow */}
            <circle cx="100" cy="100" r="61.5" fill="none" stroke="#fff" strokeWidth="0.7" opacity="0.4" />
            <circle cx="100" cy="100" r="61.5" fill="none" stroke="var(--color-accent-light)" strokeWidth="1.2" opacity="0.3"
              className="eclipse-corona" />

            {/* Moon */}
            <circle cx="100" cy="100" r="60" fill="#0c0c0d" />

            {/* Diamond ring flare — layered glow */}
            <circle cx="149" cy="70" r="10" fill="var(--color-accent-light)" opacity="0.3" filter="url(#lDiamond)"
              className={isVibrating ? 'eclipse-intro-corona-intense' : 'eclipse-corona'} />
            <circle cx="149" cy="70" r="5" fill="#fff" opacity="0.5" filter="url(#lDiamond)"
              className={isVibrating ? 'eclipse-intro-corona-intense' : 'eclipse-corona'} />
            <circle cx="149" cy="70" r="1.5" fill="#fff" opacity="0.95" />

            {/* Subtle secondary bright spot */}
            <circle cx="56" cy="140" r="4" fill="#fff" opacity="0.1" filter="url(#lDiamond)"
              className="eclipse-corona" />
          </svg>
        </div>

        <div className="h-12 flex items-center justify-center mt-2">
          {showText && (
            <h1 className={`text-4xl font-bold text-eclipse-text tracking-tight ${isIntro ? 'eclipse-intro-text' : ''}`}>
              Eclipse
            </h1>
          )}
        </div>

        {!isIntro && (
          <>
            <p className="text-eclipse-text-dim text-sm animate-pulse mt-4">{message}</p>
            <div className="mt-6 w-48">
              <div className="h-0.5 bg-eclipse-border rounded-full overflow-hidden">
                <div className="h-full bg-eclipse-purple/60 animate-pulse rounded-full" style={{ width: '60%' }} />
              </div>
            </div>
          </>
        )}
      </div>
    </div>
  )
}

export default LoadingScreen
