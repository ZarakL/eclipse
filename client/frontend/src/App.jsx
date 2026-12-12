import React, { useState, useEffect } from 'react'
import { LayoutDashboard, ListTodo, Users, Globe, Box, Settings, Activity, UserCircle, Wrench, Wifi, WifiOff } from 'lucide-react'
import { EventsOn } from '../wailsjs/runtime/runtime'
import { GetLicenseStatus } from '../wailsjs/go/main/App'
import Sidebar from './components/Sidebar'
import Header from './components/Header'
import LicenseDialog from './components/LicenseDialog'
import LoadingScreen from './components/LoadingScreen'
import UpdateModal from './components/UpdateModal'
import ShutdownModal from './components/ShutdownModal'
import OTPPanel from './components/OTPPanel'
import ForcePingPanel from './components/ForcePingPanel'
import { ConsolePane, ConsoleProvider } from './components/ConsolePane'
import Dashboard from './pages/Dashboard'
import Tasks from './pages/Tasks'
import Accounts from './pages/Accounts'
import Profiles from './pages/Profiles'
import Proxies from './pages/Proxies'
import ProxyGroups from './pages/ProxyGroups'
import Harvesters from './pages/Harvesters'
import SettingsPage from './pages/Settings'
import ToolsPage from './pages/ToolsPage'

// Hex to RGB helper
function hexToRgb(hex) {
  const h = hex.replace('#', '')
  return [parseInt(h.slice(0, 2), 16), parseInt(h.slice(2, 4), 16), parseInt(h.slice(4, 6), 16)]
}

// Darken/lighten a hex color
function adjustColor(hex, amount) {
  const [r, g, b] = hexToRgb(hex)
  const clamp = v => Math.max(0, Math.min(255, v))
  return `#${[r, g, b].map(c => clamp(c + amount).toString(16).padStart(2, '0')).join('')}`
}

// Apply accent color to CSS variables
function applyAccentColor(hex) {
  const [r, g, b] = hexToRgb(hex)
  const root = document.documentElement
  root.style.setProperty('--color-accent-rgb', `${r}, ${g}, ${b}`)
  root.style.setProperty('--color-accent', `rgb(${r}, ${g}, ${b})`)
  root.style.setProperty('--color-accent-dark', adjustColor(hex, -30))
  root.style.setProperty('--color-accent-light', adjustColor(hex, 30))
  root.style.setProperty('--color-accent-subtle', `rgba(${r}, ${g}, ${b}, 0.10)`)
  root.style.setProperty('--color-accent-border', `rgba(${r}, ${g}, ${b}, 0.25)`)
}

function App() {
  const [currentPage, setCurrentPage] = useState('dashboard')
  const [licenseRequired, setLicenseRequired] = useState(false)
  const [licenseValidated, setLicenseValidated] = useState(false)
  const [serverConnected, setServerConnected] = useState(true)
  const [showDisconnectedModal, setShowDisconnectedModal] = useState(false)
  const [isLoading, setIsLoading] = useState(true)
  const [showIntro, setShowIntro] = useState(false)
  const [isShuttingDown, setIsShuttingDown] = useState(false)
  const [shutdownStep, setShutdownStep] = useState(0)
  const [shutdownTotal, setShutdownTotal] = useState(6)
  const [shutdownMessage, setShutdownMessage] = useState('')
  const [forcePingDetached, setForcePingDetached] = useState(false)

  // Apply saved accent color on mount
  useEffect(() => {
    const saved = localStorage.getItem('eclipse_accent_color')
    if (saved) applyAccentColor(saved)
  }, [])

  const [introFading, setIntroFading] = useState(false)

  // Intro: approach 1.6s + vibrate 2s + text 0.8s + pause 0.5s + fade 0.8s = ~5.7s
  const playIntro = () => {
    const skipIntro = localStorage.getItem('eclipse_skip_intro') === 'true'
    if (skipIntro) return

    setShowIntro(true)
    // Start fading out after vibrate + text has shown
    setTimeout(() => setIntroFading(true), 4800)
    // Remove after fade completes
    setTimeout(() => {
      setShowIntro(false)
      setIntroFading(false)
    }, 5600)
  }

  useEffect(() => {
    // CRITICAL: Check backend state on mount FIRST
    const checkInitialState = async () => {
      try {
        const status = await GetLicenseStatus()

        if (status.validated) {
          setIsLoading(false)
          setLicenseValidated(true)
          setLicenseRequired(false)
          playIntro()
        } else if (status.required) {
          setIsLoading(false)
          setLicenseRequired(true)
          setLicenseValidated(false)
        }
      } catch (error) {
        console.error('Failed to check license status:', error)
        setIsLoading(false)
        setLicenseRequired(true)
      }
    }

    checkInitialState()

    EventsOn('license:required', () => {
      setIsLoading(false)
      setLicenseRequired(true)
      setLicenseValidated(false)
    })

    EventsOn('license:validated', () => {
      setIsLoading(false)
      setLicenseRequired(false)
      setLicenseValidated(true)
      playIntro()
    })

    EventsOn('license:invalid', (data) => {
      setIsLoading(false)
      setLicenseRequired(true)
      setLicenseValidated(false)
      console.error('License invalid:', data.error)
    })

    EventsOn('license:reset_required', (data) => {
      setIsLoading(false)
      setLicenseRequired(true)
      setLicenseValidated(false)
      console.warn('License reset detected:', data.error)
    })

    EventsOn('server:connected', () => {
      setServerConnected(true)
      setShowDisconnectedModal(false)
    })

    EventsOn('server:disconnected', () => {
      setServerConnected(false)
      setShowDisconnectedModal(true)
    })

    EventsOn('startup:complete', () => {
      setIsLoading(false)
      setLicenseValidated(true)
      playIntro()
    })

    EventsOn('shutdown:starting', () => {
      setIsShuttingDown(true)
      setShutdownStep(0)
      setShutdownMessage('Starting shutdown...')
    })

    EventsOn('shutdown:step', (data) => {
      setShutdownStep(data.step)
      setShutdownTotal(data.total)
      setShutdownMessage(data.message)
    })
  }, [])

  const navigation = [
    { id: 'dashboard', name: 'Dashboard', icon: LayoutDashboard },
    { id: 'tasks', name: 'Tasks', icon: ListTodo },
    { id: 'accounts', name: 'Accounts', icon: Users },
    { id: 'profiles', name: 'Profiles', icon: UserCircle },
    { id: 'proxygroups', name: 'Proxy Groups', icon: Globe },
    { id: 'harvesters', name: 'Harvesters', icon: Box },
    { id: 'tools', name: 'Tools', icon: Wrench },
    { id: 'settings', name: 'Settings', icon: Settings },
  ]

  // Pages are always mounted so transient state (login statuses, errors) survives
  // tab switches. Only the active page is visible; others are hidden via CSS.
  const pages = [
    { id: 'dashboard',  el: <Dashboard /> },
    { id: 'tasks',      el: <Tasks /> },
    { id: 'accounts',   el: <Accounts /> },
    { id: 'profiles',   el: <Profiles /> },
    { id: 'proxygroups',el: <ProxyGroups /> },
    { id: 'proxies',    el: <Proxies /> },
    { id: 'harvesters', el: <Harvesters /> },
    { id: 'tools',      el: <ToolsPage forcePingDetached={forcePingDetached} onDetachForcePing={() => setForcePingDetached(true)} /> },
    { id: 'settings',   el: <SettingsPage /> },
  ]

  // Show loading screen during startup
  if (isLoading) {
    return <LoadingScreen message="Validating license..." />
  }

  // Show ONLY license dialog if not validated
  if (licenseRequired || !licenseValidated) {
    return <LicenseDialog />
  }

  // Show intro eclipse animation
  if (showIntro) {
    return (
      <div className={introFading ? 'eclipse-intro-fadeout' : ''}>
        <LoadingScreen isIntro />
      </div>
    )
  }

  // Show shutdown as its own full-screen page
  if (isShuttingDown) {
    return (
      <ShutdownModal
        currentStep={shutdownStep}
        totalSteps={shutdownTotal}
        message={shutdownMessage}
      />
    )
  }

  return (
    <ConsoleProvider>
    <div className="flex h-screen bg-eclipse-bg">
      {/* Update Modal */}
      <UpdateModal />

      {/* Disconnected Modal */}
      {showDisconnectedModal && (
        <div className="fixed inset-0 bg-black/60 flex items-center justify-center z-50">
          <div className="bg-eclipse-bg-card rounded-lg p-6 max-w-md w-full border border-eclipse-error/40">
            <div className="flex items-center gap-3 mb-4">
              <WifiOff className="w-5 h-5 text-eclipse-error" />
              <h2 className="text-lg font-semibold text-eclipse-text">Server Disconnected</h2>
            </div>
            <p className="text-eclipse-text-secondary text-sm mb-3">
              Connection to the server was lost. All tasks have been stopped.
            </p>
            <p className="text-eclipse-text-dim text-xs">
              Please check your internet connection. The app will automatically reconnect when the server is available.
            </p>
            <button
              onClick={() => setShowDisconnectedModal(false)}
              className="mt-4 w-full bg-eclipse-error/20 hover:bg-eclipse-error/30 text-eclipse-error border border-eclipse-error/30 font-medium py-2 rounded-md text-sm transition-colors"
            >
              Close
            </button>
          </div>
        </div>
      )}

      <Sidebar
        navigation={navigation}
        currentPage={currentPage}
        setCurrentPage={setCurrentPage}
      />
      <div className="flex-1 flex flex-col overflow-hidden">
        <ConsolePane />
        <Header currentPage={currentPage} serverConnected={serverConnected} />
        <main className="flex-1 overflow-hidden">
          {pages.map(({ id, el }) => (
            <div key={id} className={currentPage === id ? 'h-full' : 'hidden'}>
              {el}
            </div>
          ))}
        </main>
      </div>

      {/* Floating OTP Panel - visible across all pages */}
      <OTPPanel />

      {/* Floating Force Ping Panel - detachable from Tools page */}
      {forcePingDetached && (
        <ForcePingPanel onDock={() => setForcePingDetached(false)} />
      )}
    </div>
    </ConsoleProvider>
  )
}

export default App
export { applyAccentColor }
