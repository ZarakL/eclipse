import React, { useState, useEffect } from 'react'
import Select from '../components/Select'
import {
  Chrome,
  Play,
  Square,
  Cookie,
  Activity,
  Plus,
  Settings,
  Trash2,
  Edit2,
  X,
  FolderOpen,
  Monitor,
  Eraser,
  Terminal,
  LogIn,
} from 'lucide-react'
import { useCookieStats } from '../contexts/CookieContext'
import { EventsOn, EventsOff } from '../../wailsjs/runtime/runtime'
import CleanupModal from '../components/CleanupModal'
import {
  GetAllHarvesterConfigs,
  CreateHarvesterConfig,
  UpdateHarvesterConfig,
  DeleteHarvesterConfig,
  StartHarvesterConfig,
  StopHarvesterConfig,
  GetRunningHarvesters,
  GetAllProxyGroups,
  GetHarvesterSettings,
  SaveHarvesterSettings,
  GetAvailableMonitors,
  GetHarvesterStatus,
  EnableHarvester,
  DisableHarvester,
  GetAPIStatus,
  GetModuleEnabled,
  SelectBrowserExecutable,
  CleanTempFolder,
  CleanTempFolderAsync,
  GetHarvesterLogs,
  GetCleanupLogs,
  FlushCookiePool,
} from '../../wailsjs/go/main/App'

// ========================================
// HARVESTER CONFIG ROW COMPONENT
// ========================================
function HarvesterConfigRow({ config, proxyGroups, isRunning, onStart, onStop, onEdit, onDelete }) {
  const proxyGroup = proxyGroups.find((g) => g.id === config.proxyGroupId)
  const proxyCount = proxyGroup?.proxies?.length || 0
  const browserCount = config.browsers?.length || 0

  return (
    <div
      className={`bg-eclipse-bg-card border rounded-xl p-4 transition-all ${
        isRunning
          ? 'border-eclipse-success/50'
          : 'border-eclipse-border hover:border-eclipse-purple/20'
      }`}
    >
      <div className="flex items-center justify-between">
        <div className="flex items-center space-x-4 flex-1 min-w-0">
          {/* Icon */}
          <div
            className={`w-10 h-10 rounded-lg flex items-center justify-center flex-shrink-0 ${
              isRunning
                ? 'bg-eclipse-success/15 border border-eclipse-success/30'
                : 'bg-eclipse-purple/15 border border-eclipse-purple/30'
            }`}
          >
            {config.type === 'login' ? (
              <LogIn
                className={`w-5 h-5 ${isRunning ? 'text-eclipse-success' : 'text-eclipse-purple'}`}
                strokeWidth={2}
              />
            ) : (
              <Chrome
                className={`w-5 h-5 ${isRunning ? 'text-eclipse-success' : 'text-eclipse-purple'}`}
                strokeWidth={2}
              />
            )}
          </div>

          {/* Name and details */}
          <div className="min-w-0 flex-1">
            <div className="flex items-center space-x-2">
              <h3 className="text-sm font-bold text-eclipse-text truncate">{config.name}</h3>
              {isRunning ? (
                <span className="px-2 py-0.5 bg-eclipse-success/20 text-eclipse-success text-xs font-semibold rounded-full">
                  Running
                </span>
              ) : (
                <span className="px-2 py-0.5 bg-eclipse-text-secondary/20 text-eclipse-text-secondary text-xs font-semibold rounded-full">
                  Idle
                </span>
              )}
            </div>
            <p className="text-xs text-eclipse-text-secondary mt-0.5">
              Type: <span className="text-eclipse-text">{config.type === 'login' ? 'Login' : config.type === 'shape2' ? 'Shape 2' : config.type === 'shape3' ? 'Shape 3 (Firefox)' : 'Shape 1'}</span>
              {' | '}
              Proxies: <span className="text-eclipse-text">{proxyGroup?.name || 'None'} ({proxyCount})</span>
              {config.type !== 'shape3' && (<>{' | '}Browsers: <span className="text-eclipse-text">{browserCount}</span></>)}
              {' | '}
              {config.type === 'shape3' ? 'Workers' : 'Windows'}: <span className="text-eclipse-text">{config.windowCount}</span>
            </p>
          </div>
        </div>

        {/* Actions */}
        <div className="flex items-center space-x-2 flex-shrink-0 ml-4">
          {isRunning ? (
            <button
              onClick={() => onStop(config.id)}
              className="px-3 py-1.5 bg-eclipse-error/20 hover:bg-eclipse-error/30 text-eclipse-error rounded-lg text-sm font-medium transition-colors flex items-center space-x-1.5"
            >
              <Square className="w-3.5 h-3.5" strokeWidth={2} />
              <span>Stop</span>
            </button>
          ) : (
            <button
              onClick={() => onStart(config.id)}
              className="px-3 py-1.5 bg-eclipse-success/20 hover:bg-eclipse-success/30 text-eclipse-success rounded-lg text-sm font-medium transition-colors flex items-center space-x-1.5"
            >
              <Play className="w-3.5 h-3.5" strokeWidth={2} />
              <span>Start</span>
            </button>
          )}
          <button
            onClick={() => onEdit(config)}
            className="p-1.5 hover:bg-eclipse-border/30 rounded-lg transition-colors"
            title="Edit"
          >
            <Edit2 className="w-4 h-4 text-eclipse-text-secondary" strokeWidth={2} />
          </button>
          <button
            onClick={() => onDelete(config.id)}
            disabled={isRunning}
            className={`p-1.5 rounded-lg transition-colors ${
              isRunning
                ? 'opacity-50 cursor-not-allowed'
                : 'hover:bg-eclipse-error/20 text-eclipse-text-secondary hover:text-eclipse-error'
            }`}
            title={isRunning ? 'Stop harvester first' : 'Delete'}
          >
            <Trash2 className="w-4 h-4" strokeWidth={2} />
          </button>
        </div>
      </div>
    </div>
  )
}

// ========================================
// ADD/EDIT HARVESTER MODAL
// ========================================
function AddHarvesterModal({ isOpen, onClose, onSave, proxyGroups, editConfig }) {
  const [type, setType] = useState('shape')
  const [name, setName] = useState('')
  const [proxyGroupId, setProxyGroupId] = useState('')
  const [windowCount, setWindowCount] = useState(3)
  const [browsers, setBrowsers] = useState([])
  const [newBrowserName, setNewBrowserName] = useState('')
  const [newBrowserPath, setNewBrowserPath] = useState('')

  useEffect(() => {
    if (editConfig) {
      setType(editConfig.type || 'shape')
      setName(editConfig.name || '')
      setProxyGroupId(editConfig.proxyGroupId || '')
      setWindowCount(editConfig.windowCount || 3)
      setBrowsers(editConfig.browsers || [])
    } else {
      setType('shape')
      setName('')
      setProxyGroupId('')
      setWindowCount(3)
      setBrowsers([])
    }
  }, [editConfig, isOpen])

  const handleAddBrowser = () => {
    if (newBrowserName && newBrowserPath) {
      setBrowsers([...browsers, { name: newBrowserName, path: newBrowserPath }])
      setNewBrowserName('')
      setNewBrowserPath('')
    }
  }

  const handleRemoveBrowser = (index) => {
    setBrowsers(browsers.filter((_, i) => i !== index))
  }

  const handleSave = () => {
    if (!name || (type !== 'shape3' && browsers.length === 0)) {
      alert('Please provide a name and at least one browser')
      return
    }

    const config = {
      id: editConfig?.id || '',
      name,
      type,
      proxyGroupId,
      browsers,
      windowCount,
    }

    onSave(config)
    onClose()
  }

  if (!isOpen) return null

  return (
    <div className="fixed inset-0 bg-black/50 flex items-center justify-center z-50">
      <div className="bg-eclipse-slate border border-eclipse-border rounded-2xl w-full max-w-lg mx-4 max-h-[90vh] overflow-y-auto">
        <div className="flex items-center justify-between p-4 border-b border-eclipse-border">
          <h2 className="text-lg font-bold text-eclipse-text">
            {editConfig ? 'Edit Harvester' : 'Add Harvester'}
          </h2>
          <button onClick={onClose} className="p-1.5 hover:bg-eclipse-border/30 rounded-lg transition-colors">
            <X className="w-5 h-5 text-eclipse-text-secondary" strokeWidth={2} />
          </button>
        </div>

        <div className="p-4 space-y-4">
          {/* Harvester Type */}
          <div>
            <label className="text-xs font-semibold text-eclipse-text-secondary uppercase tracking-wide mb-2 block">
              Harvester Type
            </label>
            <Select
              value={type}
              onChange={(e) => setType(e.target.value)}
              options={[
                { value: 'shape', label: 'Shape 1 (ATC)' },
                { value: 'shape2', label: 'Shape 2 (ATC)' },
                { value: 'shape3', label: 'Shape 3 (ATC — Firefox)' },
              ]}
              className={editConfig ? 'opacity-75 pointer-events-none' : ''}
            />
          </div>

          {/* Config Name */}
          <div>
            <label className="text-xs font-semibold text-eclipse-text-secondary uppercase tracking-wide mb-2 block">
              Config Name
            </label>
            <input
              type="text"
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder="My Shape Harvester"
              className="w-full bg-eclipse-bg border border-eclipse-border rounded-lg px-4 py-2.5 text-sm text-eclipse-text placeholder:text-eclipse-text-secondary/50 focus:border-eclipse-purple focus:outline-none focus:ring-2 focus:ring-eclipse-purple/20"
            />
          </div>

          {/* Proxy Group */}
          <div>
            <label className="text-xs font-semibold text-eclipse-text-secondary uppercase tracking-wide mb-2 block">
              Proxy Group
            </label>
            <Select
              value={proxyGroupId}
              onChange={(e) => setProxyGroupId(e.target.value)}
              placeholder="No proxy group (localhost)"
              options={proxyGroups.map(g => ({ value: g.id, label: `${g.name} (${g.proxies?.length || 0} proxies)` }))}
            />
          </div>

          {/* Browsers Section — hidden for Shape 3 (uses embedded Camoufox Firefox) */}
          {type !== 'shape3' && <div>
            <label className="text-xs font-semibold text-eclipse-text-secondary uppercase tracking-wide mb-2 block">
              Browsers
            </label>

            {/* Browser List */}
            {browsers.length > 0 && (
              <div className="space-y-2 mb-3">
                {browsers.map((browser, index) => (
                  <div
                    key={index}
                    className="flex items-center justify-between bg-eclipse-card border border-eclipse-border rounded-lg px-3 py-2"
                  >
                    <div className="min-w-0 flex-1">
                      <p className="text-sm font-medium text-eclipse-text truncate">{browser.name}</p>
                      <p className="text-xs text-eclipse-text-secondary truncate">{browser.path}</p>
                    </div>
                    <button
                      onClick={() => handleRemoveBrowser(index)}
                      className="p-1 hover:bg-eclipse-error/20 rounded transition-colors ml-2"
                    >
                      <X className="w-4 h-4 text-eclipse-text-secondary hover:text-eclipse-error" />
                    </button>
                  </div>
                ))}
              </div>
            )}

            {/* Add Browser Form */}
            <div className="bg-eclipse-bg-card border border-eclipse-border rounded-lg p-3">
              <div className="space-y-2 mb-2">
                <input
                  type="text"
                  value={newBrowserName}
                  onChange={(e) => setNewBrowserName(e.target.value)}
                  placeholder="Browser name"
                  className="w-full bg-eclipse-bg border border-eclipse-border rounded-lg px-3 py-2 text-sm text-eclipse-text placeholder:text-eclipse-text-secondary/50 focus:border-eclipse-purple focus:outline-none"
                />
                <div className="flex gap-2">
                  <input
                    type="text"
                    value={newBrowserPath}
                    onChange={(e) => setNewBrowserPath(e.target.value)}
                    placeholder="C:\path\to\browser.exe"
                    className="flex-1 bg-eclipse-bg border border-eclipse-border rounded-lg px-3 py-2 text-sm text-eclipse-text placeholder:text-eclipse-text-secondary/50 focus:border-eclipse-purple focus:outline-none"
                  />
                  <button
                    type="button"
                    onClick={async () => {
                      try {
                        const path = await SelectBrowserExecutable()
                        if (path) {
                          setNewBrowserPath(path)
                        }
                      } catch (err) {
                        console.error('Failed to select file:', err)
                      }
                    }}
                    className="flex-shrink-0 px-3 py-2 bg-eclipse-bg border border-eclipse-border rounded-lg hover:bg-eclipse-border/50 transition-colors"
                    title="Browse for executable"
                  >
                    <FolderOpen className="w-4 h-4 text-eclipse-text-secondary" strokeWidth={2} />
                  </button>
                </div>
              </div>
              <button
                onClick={handleAddBrowser}
                disabled={!newBrowserName || !newBrowserPath}
                className="w-full px-3 py-2 bg-eclipse-purple/20 hover:bg-eclipse-purple/30 text-eclipse-purple rounded-lg text-sm font-medium transition-colors flex items-center justify-center space-x-1.5 disabled:opacity-50 disabled:cursor-not-allowed"
              >
                <Plus className="w-4 h-4" strokeWidth={2} />
                <span>Add Browser</span>
              </button>
            </div>
          </div>}

          {/* Window Count / Workers */}
          <div>
            <label className="text-xs font-semibold text-eclipse-text-secondary uppercase tracking-wide mb-2 block">
              {type === 'shape3' ? 'Workers' : 'Number of Windows'}
            </label>
            <input
              type="number"
              min="1"
              max="20"
              value={windowCount}
              onChange={(e) => setWindowCount(parseInt(e.target.value) || 1)}
              className="w-full bg-eclipse-bg border border-eclipse-border rounded-lg px-4 py-2.5 text-sm text-eclipse-text focus:border-eclipse-purple focus:outline-none focus:ring-2 focus:ring-eclipse-purple/20"
            />
          </div>
        </div>

        {/* Footer */}
        <div className="flex items-center justify-end space-x-3 p-4 border-t border-eclipse-border">
          <button
            onClick={onClose}
            className="px-4 py-2 text-sm font-medium text-eclipse-text-secondary hover:text-eclipse-text transition-colors"
          >
            Cancel
          </button>
          <button
            onClick={handleSave}
            className="px-4 py-2 bg-eclipse-purple hover:bg-eclipse-purple-dark text-white rounded-lg text-sm font-semibold transition-all"
          >
            {editConfig ? 'Save Changes' : 'Create Harvester'}
          </button>
        </div>
      </div>
    </div>
  )
}

// ========================================
// HARVESTER SETTINGS MODAL
// ========================================
function HarvesterSettingsModal({ isOpen, onClose, settings, monitors, onSave }) {
  const [maxCookies, setMaxCookies] = useState(50)
  const [cookieTtlSeconds, setCookieTtlSeconds] = useState(14400)
  const [targetMonitor, setTargetMonitor] = useState(0)
  const [shapeApiHarvesterWorkers, setShapeApiHarvesterWorkers] = useState(6)
  const [sidecarPoolSize, setSidecarPoolSize] = useState(5)

  useEffect(() => {
    if (settings) {
      setMaxCookies(settings.maxCookies || 50)
      setCookieTtlSeconds(settings.cookieTtlSeconds || 14400)
      setTargetMonitor(settings.targetMonitor || 0)
      setShapeApiHarvesterWorkers(settings.shapeApiHarvesterWorkers || 6)
      setSidecarPoolSize(settings.sidecarPoolSize || 5)
    }
  }, [settings, isOpen])

  const handleSave = () => {
    onSave(maxCookies, cookieTtlSeconds, targetMonitor, shapeApiHarvesterWorkers, sidecarPoolSize)
    onClose()
  }

  if (!isOpen) return null

  return (
    <div className="fixed inset-0 bg-black/50 flex items-center justify-center z-50">
      <div className="bg-eclipse-slate border border-eclipse-border rounded-2xl w-full max-w-md mx-4">
        <div className="flex items-center justify-between p-4 border-b border-eclipse-border">
          <h2 className="text-lg font-bold text-eclipse-text">Harvester Settings</h2>
          <button onClick={onClose} className="p-1.5 hover:bg-eclipse-border/30 rounded-lg transition-colors">
            <X className="w-5 h-5 text-eclipse-text-secondary" strokeWidth={2} />
          </button>
        </div>

        <div className="p-4 space-y-4">
          {/* Max Cookies */}
          <div>
            <label className="text-xs font-semibold text-eclipse-text-secondary uppercase tracking-wide mb-2 block">
              Maximum Cookies in Bank
            </label>
            <input
              type="number"
              min="1"
              value={maxCookies}
              onChange={(e) => setMaxCookies(parseInt(e.target.value) || 50)}
              className="w-full bg-eclipse-bg border border-eclipse-border rounded-lg px-4 py-2.5 text-sm text-eclipse-text focus:border-eclipse-purple focus:outline-none focus:ring-2 focus:ring-eclipse-purple/20"
            />
            <p className="text-xs text-eclipse-text-secondary mt-1">Pool stops generating once this count is reached (no upper limit)</p>
          </div>

          {/* Cookie TTL */}
          <div>
            <label className="text-xs font-semibold text-eclipse-text-secondary uppercase tracking-wide mb-2 block">
              Cookie Expiry (seconds)
            </label>
            <input
              type="number"
              min="60"
              value={cookieTtlSeconds}
              onChange={(e) => setCookieTtlSeconds(parseInt(e.target.value) || 14400)}
              className="w-full bg-eclipse-bg border border-eclipse-border rounded-lg px-4 py-2.5 text-sm text-eclipse-text focus:border-eclipse-purple focus:outline-none focus:ring-2 focus:ring-eclipse-purple/20"
            />
            <p className="text-xs text-eclipse-text-secondary mt-1">
              Time until cookies are auto-deleted ({Math.round(cookieTtlSeconds / 60)} minutes, no upper limit)
            </p>
          </div>

          {/* Shape API Harvester Workers */}
          <div>
            <label className="text-xs font-semibold text-eclipse-text-secondary uppercase tracking-wide mb-2 block">
              Shape API Harvester Workers
            </label>
            <input
              type="number"
              min="1"
              max="10"
              value={shapeApiHarvesterWorkers}
              onChange={(e) => setShapeApiHarvesterWorkers(parseInt(e.target.value) || 6)}
              className="w-full bg-eclipse-bg border border-eclipse-border rounded-lg px-4 py-2.5 text-sm text-eclipse-text focus:border-eclipse-purple focus:outline-none focus:ring-2 focus:ring-eclipse-purple/20"
            />
            <p className="text-xs text-eclipse-text-secondary mt-1">
              Parallel ClearCaptcha shape_cheap workers. 6 is the measured safe cap (CC returns 500 at 7+).
            </p>
          </div>

          {/* Sidecar Pool Size */}
          <div>
            <label className="text-xs font-semibold text-eclipse-text-secondary uppercase tracking-wide mb-2 block">
              API Concurrent Workers
            </label>
            <input
              type="number"
              min="1"
              max="20"
              value={sidecarPoolSize}
              onChange={(e) => setSidecarPoolSize(parseInt(e.target.value) || 5)}
              className="w-full bg-eclipse-bg border border-eclipse-border rounded-lg px-4 py-2.5 text-sm text-eclipse-text focus:border-eclipse-purple focus:outline-none focus:ring-2 focus:ring-eclipse-purple/20"
            />
            <p className="text-xs text-eclipse-text-secondary mt-1">
              Headless Chrome tabs for local Shape header generation. Each tab handles one generate at a time (~6s). Applied on next restart.
            </p>
          </div>

          {/* Target Monitor */}
          <div>
            <label className="text-xs font-semibold text-eclipse-text-secondary uppercase tracking-wide mb-2 block">
              Target Monitor
            </label>
            <Select
              value={targetMonitor}
              onChange={(e) => setTargetMonitor(parseInt(e.target.value))}
              options={[
                { value: 0, label: 'Auto-distribute' },
                ...monitors.map(m => ({ value: m.id, label: `Monitor ${m.id} (${m.width}x${m.height})${m.isPrimary ? ' - Primary' : ''}` }))
              ]}
            />
          </div>
        </div>

        {/* Footer */}
        <div className="flex items-center justify-end space-x-3 p-4 border-t border-eclipse-border">
          <button
            onClick={onClose}
            className="px-4 py-2 text-sm font-medium text-eclipse-text-secondary hover:text-eclipse-text transition-colors"
          >
            Cancel
          </button>
          <button
            onClick={handleSave}
            className="px-4 py-2 bg-eclipse-purple hover:bg-eclipse-purple-dark text-white rounded-lg text-sm font-semibold transition-all"
          >
            Save Settings
          </button>
        </div>
      </div>
    </div>
  )
}

// ========================================
// MAIN HARVESTERS PAGE
// ========================================
function Harvesters() {
  const [configs, setConfigs] = useState([])
  const [proxyGroups, setProxyGroups] = useState([])
  const [runningConfigs, setRunningConfigs] = useState([])
  const [monitors, setMonitors] = useState([])
  const [settings, setSettings] = useState(null)
  const [status, setStatus] = useState({ running: false })
  const [apiStatus, setApiStatus] = useState({ available: false })

  const [showAddModal, setShowAddModal] = useState(false)
  const [showSettingsModal, setShowSettingsModal] = useState(false)
  const [editConfig, setEditConfig] = useState(null)
  const [loading, setLoading] = useState(false)

  // Gatsbie API state
  const [gatsbieEnabled, setGatsbieEnabled] = useState(false)
  const [gatsbieProxyGroupId, setGatsbieProxyGroupId] = useState('')
  // Live module-enabled flag driven by Railway pushes — when the admin disables
  // api_harvester on the dashboard, this flips to false within ~100ms via the
  // module:changed Wails event, and the toggle goes read-only.
  const [apiHarvesterModuleEnabled, setApiHarvesterModuleEnabled] = useState(true)
  // Transient toast shown when the harvester is force-disabled by the admin.
  const [serverForcedDisableNotice, setServerForcedDisableNotice] = useState(null)

  // Log viewer state
  const [showLogs, setShowLogs] = useState(false)
  const [harvesterLogs, setHarvesterLogs] = useState([])
  const [showCleanupLogs, setShowCleanupLogs] = useState(false)
  const [cleanupLogs, setCleanupLogs] = useState([])

  // Cleanup modal state
  const [showCleanupModal, setShowCleanupModal] = useState(false)
  const [cleanupProgress, setCleanupProgress] = useState({ current: 0, total: 0, cleaned: 0, skipped: 0 })
  const [cleanupComplete, setCleanupComplete] = useState(false)
  const [cleanupMessage, setCleanupMessage] = useState('')

  // Use global cookie stats from context (updates in real-time across all tabs)
  const cookieStats = useCookieStats()

  useEffect(() => {
    loadData()
    // Seed the module-enabled flag on mount. Subsequent updates come from module:changed.
    GetModuleEnabled('api_harvester').then(setApiHarvesterModuleEnabled).catch(() => {})

    // Keep polling as fallback (every 3s) for harvester status only
    const interval = setInterval(loadRunningStatus, 3000)

    // Listen for cleanup progress events
    EventsOn('cleanup:progress', (data) => {
      setCleanupProgress({
        current: data.current,
        total: data.total,
        cleaned: data.cleaned,
        skipped: data.skipped,
      })
    })

    // Listen for cookie count updates from API harvester
    EventsOn('harvester:cookies_updated', (data) => {
      setStatus(prev => ({
        ...prev,
        cookieCount: data.cookieCount || data.activeCount || prev.cookieCount,
      }))
    })

    // Listen for cleanup completion events
    EventsOn('cleanup:complete', (data) => {
      setCleanupComplete(true)
      setCleanupMessage(data.message)
      setCleanupProgress((prev) => ({
        ...prev,
        cleaned: data.cleaned,
        skipped: data.skipped,
      }))
    })

    // Symmetric module change event — fires on both enable and disable so the
    // UI can react without waiting for the 3s poll or a tab switch.
    EventsOn('module:changed', (data) => {
      if (data?.module !== 'api_harvester') return
      setApiHarvesterModuleEnabled(!!data.enabled)
      if (!data.enabled) {
        // Force the toggle off immediately and refresh state from the backend.
        setGatsbieEnabled(false)
      }
      loadData()
    })

    // Legacy event — kept for this release in case the disable path still emits it.
    // Force-disables the toggle and shows a transient banner so the user knows why.
    EventsOn('module:disabled', (data) => {
      if (data?.module !== 'api_harvester') return
      setApiHarvesterModuleEnabled(false)
      setGatsbieEnabled(false)
      setServerForcedDisableNotice('API harvester was disabled by admin — stopping harvester.')
      setTimeout(() => setServerForcedDisableNotice(null), 6000)
      loadData()
    })

    return () => {
      clearInterval(interval)
      EventsOff('cleanup:progress')
      EventsOff('cleanup:complete')
      EventsOff('harvester:cookies_updated')
      EventsOff('module:changed')
      EventsOff('module:disabled')
    }
  }, [])

  // Poll harvester logs when log viewer is open
  useEffect(() => {
    if (!showLogs) return

    const fetchLogs = async () => {
      try {
        const logs = await GetHarvesterLogs()
        setHarvesterLogs(logs || [])
      } catch (err) {
        console.error('Failed to fetch harvester logs:', err)
      }
    }

    fetchLogs()
    const logInterval = setInterval(fetchLogs, 2000)
    return () => clearInterval(logInterval)
  }, [showLogs])

  // Poll cleanup logs when cleanup log viewer is open
  useEffect(() => {
    if (!showCleanupLogs) return

    const fetchLogs = async () => {
      try {
        const logs = await GetCleanupLogs()
        setCleanupLogs(logs || [])
      } catch (err) {
        console.error('Failed to fetch cleanup logs:', err)
      }
    }

    fetchLogs()
    const interval = setInterval(fetchLogs, 2000)
    return () => clearInterval(interval)
  }, [showCleanupLogs])

  const loadData = async () => {
    try {
      const [
        configsData,
        groupsData,
        runningData,
        monitorsData,
        settingsData,
        statusData,
        apiStatusData,
      ] = await Promise.all([
        GetAllHarvesterConfigs(),
        GetAllProxyGroups(),
        GetRunningHarvesters(),
        GetAvailableMonitors(),
        GetHarvesterSettings(),
        GetHarvesterStatus(),
        GetAPIStatus(),
      ])

      setConfigs(configsData || [])
      setProxyGroups(groupsData || [])
      setRunningConfigs(runningData || [])
      setMonitors(monitorsData || [])
      setSettings(settingsData || { maxCookies: 50, cookieTtlSeconds: 14400, targetMonitor: 0, shapeApiHarvesterWorkers: 6 })
      setStatus(statusData || { running: false })
      setApiStatus(apiStatusData || { available: false })

      // Check if Gatsbie API is the active harvester
      setGatsbieEnabled(statusData?.activeHarvester === 'api')
      // Restore proxy group selection from backend
      if (statusData?.gatsbieProxyGroupId) {
        setGatsbieProxyGroupId(statusData.gatsbieProxyGroupId)
      }
    } catch (err) {
      console.error('Failed to load harvester data:', err)
    }
  }

  const loadRunningStatus = async () => {
    try {
      const [runningData, statusData] = await Promise.all([
        GetRunningHarvesters(),
        GetHarvesterStatus(),
      ])
      setRunningConfigs(runningData || [])
      setStatus(statusData || { running: false })

      // Sync gatsbieEnabled with actual status
      setGatsbieEnabled(statusData?.activeHarvester === 'api')
    } catch (err) {
      console.error('Failed to load running status:', err)
    }
  }

  const handleCreateConfig = async (config) => {
    setLoading(true)
    try {
      if (config.id) {
        await UpdateHarvesterConfig(config)
      } else {
        await CreateHarvesterConfig(config)
      }
      await loadData()
    } catch (err) {
      console.error('Failed to save config:', err)
      alert(`Failed to save config: ${err}`)
    } finally {
      setLoading(false)
    }
  }

  const handleDeleteConfig = async (configId) => {
    if (!confirm('Are you sure you want to delete this harvester config?')) return

    setLoading(true)
    try {
      await DeleteHarvesterConfig(configId)
      await loadData()
    } catch (err) {
      console.error('Failed to delete config:', err)
      alert(`Failed to delete config: ${err}`)
    } finally {
      setLoading(false)
    }
  }

  const handleStartConfig = async (configId) => {
    setLoading(true)
    try {
      await StartHarvesterConfig(configId)
      await loadRunningStatus()
    } catch (err) {
      console.error('Failed to start config:', err)
      alert(`Failed to start harvester: ${err}`)
    } finally {
      setLoading(false)
    }
  }

  const handleStopConfig = async (configId) => {
    setLoading(true)
    try {
      await StopHarvesterConfig(configId)
      await loadRunningStatus()
    } catch (err) {
      console.error('Failed to stop config:', err)
      alert(`Failed to stop harvester: ${err}`)
    } finally {
      setLoading(false)
    }
  }

  const handleSaveSettings = async (maxCookies, cookieTtlSeconds, targetMonitor, shapeApiHarvesterWorkers, sidecarPoolSize) => {
    try {
      await SaveHarvesterSettings(maxCookies, cookieTtlSeconds, targetMonitor, shapeApiHarvesterWorkers, sidecarPoolSize)
      await loadData()
    } catch (err) {
      console.error('Failed to save settings:', err)
      alert(`Failed to save settings: ${err}`)
    }
  }

  const handleToggleGatsbie = async () => {
    setLoading(true)
    try {
      if (gatsbieEnabled) {
        await DisableHarvester()
        setGatsbieEnabled(false)
      } else {
        await EnableHarvester('api', gatsbieProxyGroupId)
        setGatsbieEnabled(true)
      }
      await loadData()
    } catch (err) {
      console.error('Failed to toggle Shape API:', err)
      alert(`Failed to toggle Shape API: ${err}`)
    } finally {
      setLoading(false)
    }
  }

  const handleEditConfig = (config) => {
    setEditConfig(config)
    setShowAddModal(true)
  }

  const handleCleanTempFolder = async () => {
    try {
      const result = await CleanTempFolder()

      if (result.status === 'empty') {
        // No profiles to clean - show a brief toast/alert
        alert(result.message)
        return
      }

      if (result.status === 'error') {
        alert(result.message)
        return
      }

      // Profiles found - show modal and start async cleanup
      setCleanupProgress({ current: 0, total: result.total, cleaned: 0, skipped: 0 })
      setCleanupComplete(false)
      setCleanupMessage('')
      setShowCleanupModal(true)

      // Start async cleanup
      CleanTempFolderAsync()
    } catch (err) {
      console.error('Failed to clean temp folder:', err)
      alert(`Failed to clean temp folder: ${err}`)
    }
  }

  const handleCloseCleanupModal = () => {
    setShowCleanupModal(false)
    // Reset state for next time
    setCleanupProgress({ current: 0, total: 0, cleaned: 0, skipped: 0 })
    setCleanupComplete(false)
    setCleanupMessage('')
  }

  const handleFlushCookies = async () => {
    if (!confirm('Flush all cookies from the pool? This cannot be undone.')) return
    try {
      const result = await FlushCookiePool()
      if (result.success) {
        alert(`Flushed ${result.count} cookie${result.count === 1 ? '' : 's'} from the pool.`)
      } else {
        alert(`Failed to flush cookies: ${result.error}`)
      }
    } catch (err) {
      alert(`Error flushing cookies: ${err}`)
    }
  }

  return (
    <div className="h-full flex flex-col">
      {/* Header */}
      <div className="px-6 py-4 border-b border-eclipse-border">
        <div className="flex items-center justify-between">
          <div>
            <h2 className="text-lg font-semibold text-eclipse-text">Harvesters</h2>
            <p className="text-sm text-eclipse-text-secondary mt-0.5">
              Manage cookie harvester configurations
            </p>
          </div>

          {/* Status Indicators */}
          <div className="flex items-center space-x-6">
            <div className="flex items-center space-x-3">
              <div className="w-10 h-10 rounded-lg bg-eclipse-purple/15 border border-eclipse-purple/30 flex items-center justify-center">
                <Cookie className="w-5 h-5 text-eclipse-purple" strokeWidth={2} />
              </div>
              <div>
                <p className="text-xs text-eclipse-text-secondary uppercase tracking-wide">Cookies</p>
                <p className="text-sm font-semibold text-eclipse-text transition-all duration-300">{cookieStats.total}</p>
              </div>
            </div>
          </div>
        </div>
      </div>

      {/* Content */}
      <div className="flex-1 overflow-auto p-6">
        <div className="max-w-5xl space-y-6">
          {/* Action Buttons */}
          <div className="flex items-center space-x-3">
            <button
              onClick={() => {
                setEditConfig(null)
                setShowAddModal(true)
              }}
              className="px-4 py-2.5 bg-eclipse-purple hover:bg-eclipse-purple-dark text-white rounded-lg text-sm font-semibold transition-all flex items-center space-x-2"
            >
              <Plus className="w-4 h-4" strokeWidth={2} />
              <span>Add Harvester</span>
            </button>
            <button
              onClick={() => setShowSettingsModal(true)}
              className="px-4 py-2.5 bg-eclipse-card hover:bg-eclipse-border/30 border border-eclipse-border text-eclipse-text rounded-lg text-sm font-medium transition-all flex items-center space-x-2"
            >
              <Settings className="w-4 h-4" strokeWidth={2} />
              <span>Harvester Settings</span>
            </button>
            <button
              onClick={handleCleanTempFolder}
              className="px-4 py-2.5 bg-eclipse-card hover:bg-eclipse-border/30 border border-eclipse-border text-eclipse-text rounded-lg text-sm font-medium transition-all flex items-center space-x-2"
              title="Clean up old rod browser profiles from temp folder"
            >
              <Eraser className="w-4 h-4" strokeWidth={2} />
              <span>Clean Temp Folder</span>
            </button>
            <button
              onClick={() => setShowLogs(!showLogs)}
              className={`px-4 py-2.5 border rounded-lg text-sm font-medium transition-all flex items-center space-x-2 ${
                showLogs
                  ? 'bg-eclipse-purple/20 border-eclipse-purple/50 text-eclipse-purple'
                  : 'bg-eclipse-card hover:bg-eclipse-border/30 border-eclipse-border text-eclipse-text'
              }`}
              title="View harvester logs"
            >
              <Terminal className="w-4 h-4" strokeWidth={2} />
              <span>View Logs</span>
            </button>
            <button
              onClick={() => setShowCleanupLogs(!showCleanupLogs)}
              className={`px-4 py-2.5 border rounded-lg text-sm font-medium transition-all flex items-center space-x-2 ${
                showCleanupLogs
                  ? 'bg-eclipse-purple/20 border-eclipse-purple/50 text-eclipse-purple'
                  : 'bg-eclipse-card hover:bg-eclipse-border/30 border-eclipse-border text-eclipse-text'
              }`}
              title="View browser profile cleanup logs"
            >
              <Trash2 className="w-4 h-4" strokeWidth={2} />
              <span>Cleanup Logs</span>
            </button>
            <button
              onClick={handleFlushCookies}
              className="px-4 py-2.5 bg-eclipse-error/10 hover:bg-eclipse-error/20 border border-eclipse-error/30 text-eclipse-error rounded-lg text-sm font-medium transition-all flex items-center space-x-2"
              title="Remove all cookies from the pool"
            >
              <Cookie className="w-4 h-4" strokeWidth={2} />
              <span>Flush Cookies</span>
            </button>
          </div>

          {/* Log Viewer Panel */}
          {showLogs && (
            <div className="bg-eclipse-bg border border-eclipse-border rounded-xl overflow-hidden">
              <div className="flex items-center justify-between px-4 py-2 border-b border-eclipse-border bg-eclipse-bg-card">
                <div className="flex items-center space-x-2">
                  <Terminal className="w-4 h-4 text-eclipse-text-secondary" strokeWidth={2} />
                  <span className="text-xs font-semibold text-eclipse-text-secondary uppercase tracking-wide">
                    Harvester Logs
                  </span>
                  <span className="text-xs text-eclipse-text-secondary">
                    ({harvesterLogs.length} lines)
                  </span>
                </div>
                <button
                  onClick={() => setShowLogs(false)}
                  className="p-1 hover:bg-eclipse-border/30 rounded transition-colors"
                >
                  <X className="w-4 h-4 text-eclipse-text-secondary" strokeWidth={2} />
                </button>
              </div>
              <div
                className="p-3 max-h-64 overflow-y-auto font-mono text-xs leading-relaxed"
                ref={(el) => {
                  if (el) el.scrollTop = el.scrollHeight
                }}
              >
                {harvesterLogs.length === 0 ? (
                  <p className="text-eclipse-text-secondary italic">
                    No harvester logs yet. Start a harvester to see output here.
                  </p>
                ) : (
                  harvesterLogs.map((line, i) => (
                    <div
                      key={i}
                      className={`py-0.5 ${
                        line.includes('CRASHED') || line.includes('ERROR') || line.includes('FATAL')
                          ? 'text-eclipse-error'
                          : line.includes('HARVEST') || line.includes('cleanly')
                            ? 'text-eclipse-success'
                            : 'text-eclipse-text-secondary'
                      }`}
                    >
                      {line}
                    </div>
                  ))
                )}
              </div>
            </div>
          )}

          {/* Cleanup Log Viewer Panel */}
          {showCleanupLogs && (
            <div className="bg-eclipse-bg border border-eclipse-border rounded-xl overflow-hidden">
              <div className="flex items-center justify-between px-4 py-2 border-b border-eclipse-border bg-eclipse-bg-card">
                <div className="flex items-center space-x-2">
                  <Trash2 className="w-4 h-4 text-eclipse-text-secondary" strokeWidth={2} />
                  <span className="text-xs font-semibold text-eclipse-text-secondary uppercase tracking-wide">
                    Cleanup Logs
                  </span>
                  <span className="text-xs text-eclipse-text-secondary">
                    ({cleanupLogs.length} lines)
                  </span>
                </div>
                <button
                  onClick={() => setShowCleanupLogs(false)}
                  className="p-1 hover:bg-eclipse-border/30 rounded transition-colors"
                >
                  <X className="w-4 h-4 text-eclipse-text-secondary" strokeWidth={2} />
                </button>
              </div>
              <div
                className="p-3 max-h-64 overflow-y-auto font-mono text-xs leading-relaxed"
                ref={(el) => {
                  if (el) el.scrollTop = el.scrollHeight
                }}
              >
                {cleanupLogs.length === 0 ? (
                  <p className="text-eclipse-text-secondary italic">
                    No cleanup logs yet. The cleanup service runs every 30 minutes.
                  </p>
                ) : (
                  cleanupLogs.map((line, i) => (
                    <div
                      key={i}
                      className={`py-0.5 ${
                        line.includes('Deleted') || line.includes('complete')
                          ? 'text-eclipse-success'
                          : line.includes('Skipped') || line.includes('error')
                            ? 'text-yellow-400'
                            : 'text-eclipse-text-secondary'
                      }`}
                    >
                      {line}
                    </div>
                  ))
                )}
              </div>
            </div>
          )}

          {/* Shape Harvesters Section */}
          <div>
            <h3 className="text-sm font-bold text-eclipse-text-secondary uppercase tracking-wide mb-3">
              Shape Harvesters
            </h3>
            {configs.filter(c => c.type !== 'login').length === 0 ? (
              <div className="bg-eclipse-bg-card border border-eclipse-border rounded-xl p-8 text-center">
                <Chrome className="w-12 h-12 text-eclipse-text-secondary/50 mx-auto mb-3" strokeWidth={1.5} />
                <p className="text-sm text-eclipse-text-secondary">
                  No shape harvester configs yet. Click "Add Harvester" to create one.
                </p>
              </div>
            ) : (
              <div className="space-y-3">
                {configs.filter(c => c.type !== 'login').map((config) => (
                  <HarvesterConfigRow
                    key={config.id}
                    config={config}
                    proxyGroups={proxyGroups}
                    isRunning={runningConfigs.includes(config.id)}
                    onStart={handleStartConfig}
                    onStop={handleStopConfig}
                    onEdit={handleEditConfig}
                    onDelete={handleDeleteConfig}
                  />
                ))}
              </div>
            )}
          </div>

          {/* API Harvester Section */}
          <div>
            <h3 className="text-sm font-bold text-eclipse-text-secondary uppercase tracking-wide mb-3">
              API Harvester
            </h3>
            <div
              className={`bg-eclipse-bg-card border rounded-xl p-5 transition-all ${
                gatsbieEnabled
                  ? 'border-eclipse-success/50'
                  : !apiHarvesterModuleEnabled
                  ? 'border-eclipse-error/40'
                  : 'border-eclipse-border'
              }`}
            >
              <div className="flex items-center justify-between">
                <div className="flex items-center space-x-2">
                  <h3 className="text-base font-bold text-eclipse-text">API</h3>
                  {gatsbieEnabled && (
                    <span className="px-2 py-0.5 bg-eclipse-success/20 text-eclipse-success text-xs font-semibold rounded-full">
                      Active
                    </span>
                  )}
                  {!apiHarvesterModuleEnabled && (
                    <span className="px-2 py-0.5 bg-eclipse-error/20 text-eclipse-error text-xs font-semibold rounded-full">
                      Disabled by admin
                    </span>
                  )}
                </div>

                <div className="flex items-center space-x-3">
                  {/* Proxy group selector stays visible in ALL states so the user can see/change
                     their proxy assignment regardless of whether the harvester is running or has
                     been revoked server-side. Disabled while running (prevents mid-run changes)
                     or while revoked (no point choosing a proxy for a disabled module). */}
                  <Select
                    value={gatsbieProxyGroupId}
                    onChange={(e) => setGatsbieProxyGroupId(e.target.value)}
                    placeholder="No proxy group"
                    options={proxyGroups.map(g => ({ value: g.id, label: `${g.name} (${g.proxies?.length || 0})` }))}
                    className={(gatsbieEnabled || !apiHarvesterModuleEnabled) ? 'opacity-50 pointer-events-none' : ''}
                  />

                  <button
                    onClick={handleToggleGatsbie}
                    disabled={loading || !apiStatus.available || !apiHarvesterModuleEnabled}
                    className={`px-4 py-2 rounded-lg text-sm font-semibold transition-all flex items-center space-x-2 ${
                      gatsbieEnabled
                        ? 'bg-eclipse-error/20 hover:bg-eclipse-error/30 text-eclipse-error'
                        : 'bg-eclipse-purple hover:bg-eclipse-purple-dark text-white'
                    } ${(loading || !apiStatus.available || !apiHarvesterModuleEnabled) ? 'opacity-50 cursor-not-allowed' : ''}`}
                  >
                    {gatsbieEnabled ? (
                      <>
                        <Square className="w-4 h-4" strokeWidth={2} />
                        <span>Disable</span>
                      </>
                    ) : (
                      <>
                        <Play className="w-4 h-4" strokeWidth={2} />
                        <span>Enable</span>
                      </>
                    )}
                  </button>
                </div>
              </div>

              {/* Server-forced-disable banner — appears briefly when admin revokes module */}
              {serverForcedDisableNotice && (
                <div className="mt-4 p-3 rounded-lg bg-eclipse-error/10 border border-eclipse-error/30 text-sm text-eclipse-error">
                  {serverForcedDisableNotice}
                </div>
              )}

              {/* Persistent server-revoked notice — shown whenever the module is disabled,
                 regardless of whether the transient toast is still showing */}
              {!apiHarvesterModuleEnabled && !serverForcedDisableNotice && (
                <div className="mt-4 p-3 rounded-lg bg-eclipse-bg-elevated border border-eclipse-border text-sm text-eclipse-text-secondary">
                  API harvester has been disabled on your license. Contact admin to re-enable.
                </div>
              )}

              {/* API Harvester Stats — shown when enabled AND module is still permitted */}
              {gatsbieEnabled && apiHarvesterModuleEnabled && status?.apiStats && (
                <div className="mt-4 pt-4 border-t border-eclipse-border">
                  <div className="grid grid-cols-4 gap-3">
                    <div className="bg-eclipse-bg-elevated rounded-lg p-3 text-center">
                      <div className="text-lg font-bold text-eclipse-text">
                        {status.cookieCount || 0}
                      </div>
                      <div className="text-xs text-eclipse-text-secondary mt-1">Pool</div>
                    </div>
                    <div className="bg-eclipse-bg-elevated rounded-lg p-3 text-center">
                      <div className="text-lg font-bold text-eclipse-success">
                        {status.apiStats?.totalGenerated || 0}
                      </div>
                      <div className="text-xs text-eclipse-text-secondary mt-1">Generated</div>
                    </div>
                    <div className="bg-eclipse-bg-elevated rounded-lg p-3 text-center">
                      <div className="text-lg font-bold text-eclipse-error">
                        {status.apiStats?.totalErrors || 0}
                      </div>
                      <div className="text-xs text-eclipse-text-secondary mt-1">Errors</div>
                    </div>
                  </div>
                </div>
              )}

              {/* Show cookie count even without full stats */}
              {gatsbieEnabled && apiHarvesterModuleEnabled && !status?.apiStats && status?.cookieCount > 0 && (
                <div className="mt-3 text-sm text-eclipse-text-secondary">
                  Pool: {status.cookieCount} cookies
                </div>
              )}
            </div>
          </div>

        </div>
      </div>

      {/* Modals */}
      <AddHarvesterModal
        isOpen={showAddModal}
        onClose={() => {
          setShowAddModal(false)
          setEditConfig(null)
        }}
        onSave={handleCreateConfig}
        proxyGroups={proxyGroups}
        editConfig={editConfig}
      />

      <HarvesterSettingsModal
        isOpen={showSettingsModal}
        onClose={() => setShowSettingsModal(false)}
        settings={settings}
        monitors={monitors}
        onSave={handleSaveSettings}
      />

      <CleanupModal
        isOpen={showCleanupModal}
        onClose={handleCloseCleanupModal}
        current={cleanupProgress.current}
        total={cleanupProgress.total}
        cleaned={cleanupProgress.cleaned}
        skipped={cleanupProgress.skipped}
        isComplete={cleanupComplete}
        message={cleanupMessage}
      />
    </div>
  )
}

export default Harvesters
