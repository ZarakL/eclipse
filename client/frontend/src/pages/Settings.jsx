import React, { useState, useEffect } from 'react'
import { Bell, Volume2, Plus, Trash2, Save, Zap, FlaskConical, Settings as SettingsIcon, FolderOpen, Mail, Upload, ChevronLeft, ChevronRight, CheckCircle, XCircle, RefreshCw, Power, PowerOff, Download, Database, ArrowUpFromLine, ArrowDownToLine } from 'lucide-react'
import ConfirmDialog from '../components/ConfirmDialog'
import { applyAccentColor } from '../App'
import { GetWebhookConfig, SaveWebhook, TestWebhook, GetBotSettings, SaveBotSettings, SelectBrowserExecutable, GetIMAPAccounts, AddIMAPAccount, RemoveIMAPAccount, TestIMAPAccount, ToggleIMAPAccount, ImportIMAPAccounts, CheckForUpdatesManual, SelectExportPath, SelectImportPath, ExportAllData, ImportAllDataPeek, ImportAllData, RestartApp } from '../../wailsjs/go/main/App'

const IMAP_PRESETS = {
  gmail:  { host: 'imap.gmail.com', port: 993 },
  icloud: { host: 'imap.mail.me.com', port: 993 },
  yahoo:  { host: 'imap.mail.yahoo.com', port: 993 },
  custom: { host: '', port: 993 },
}

const IMAP_PAGE_SIZE = 50

function Settings() {
  const [activeTab, setActiveTab] = useState('general')
  const [webhookURL, setWebhookURL] = useState('')
  const [webhookEnabled, setWebhookEnabled] = useState(false)
  const [isSaving, setIsSaving] = useState(false)
  const [isTesting, setIsTesting] = useState(false)
  const [message, setMessage] = useState({ type: '', text: '' })
  const [botSettings, setBotSettings] = useState(null)

  // IMAP state
  const [imapAccounts, setImapAccounts] = useState([])
  const [imapProvider, setImapProvider] = useState('gmail')
  const [imapEmail, setImapEmail] = useState('')
  const [imapPassword, setImapPassword] = useState('')
  const [imapHost, setImapHost] = useState('')
  const [imapPort, setImapPort] = useState(993)
  const [imapAdding, setImapAdding] = useState(false)
  const [imapImportText, setImapImportText] = useState('')
  const [imapImportProvider, setImapImportProvider] = useState('gmail')
  const [imapImporting, setImapImporting] = useState(false)
  const [imapImportResults, setImapImportResults] = useState(null)
  const [imapPage, setImapPage] = useState(0)
  const [imapTestingId, setImapTestingId] = useState(null)
  const [skipIntro, setSkipIntro] = useState(() => localStorage.getItem('eclipse_skip_intro') === 'true')
  const [accentColor, setAccentColor] = useState(() => localStorage.getItem('eclipse_accent_color') || '#9333EA')

  // Update check state
  const [updateChecking, setUpdateChecking] = useState(false)
  const [updateResult, setUpdateResult] = useState(null) // { kind: 'up_to_date'|'update_available'|'error', text }

  const handleCheckForUpdates = async () => {
    setUpdateChecking(true)
    setUpdateResult(null)
    try {
      const result = await CheckForUpdatesManual()
      if (result?.status === 'up_to_date') {
        setUpdateResult({ kind: 'up_to_date', text: `You're on the latest version (v${result.current_version}).` })
      } else if (result?.status === 'update_available') {
        // UpdateModal fires via the "update:available" event; show inline too.
        setUpdateResult({ kind: 'update_available', text: `Update available: v${result.latest_version}.` })
      } else {
        setUpdateResult({ kind: 'error', text: 'Unexpected response from server.' })
      }
    } catch (err) {
      setUpdateResult({ kind: 'error', text: `Check failed: ${err?.message || err}` })
    } finally {
      setUpdateChecking(false)
      // Clear inline message after a few seconds (keep 'update_available' longer)
      setTimeout(() => setUpdateResult(null), 6000)
    }
  }

  // App-Data export/import state and flows.
  const [appDataBusy, setAppDataBusy] = useState(false)
  const [appDataStatus, setAppDataStatus] = useState(null) // { kind: 'ok'|'err', text }
  const [exportPasswordPrompt, setExportPasswordPrompt] = useState(null) // { path }
  const [importPrompt, setImportPrompt] = useState(null) // { path, preview, password, mode }

  const showAppDataStatus = (kind, text, ttlMs = 6000) => {
    setAppDataStatus({ kind, text })
    if (ttlMs > 0) setTimeout(() => setAppDataStatus(null), ttlMs)
  }

  const handleExportClick = async () => {
    try {
      const path = await SelectExportPath()
      if (!path) return
      // Open password-choice dialog (empty = auto mode)
      setExportPasswordPrompt({ path, password: '', confirm: '', showPw: false })
    } catch (err) {
      showAppDataStatus('err', `Export dialog failed: ${err?.message || err}`)
    }
  }

  const runExport = async (path, password) => {
    setExportPasswordPrompt(null)
    setAppDataBusy(true)
    setAppDataStatus(null)
    try {
      const summary = await ExportAllData(path, password || '')
      const sizeKB = (summary.byteSize / 1024).toFixed(1)
      const counts = summary.counts || {}
      const parts = Object.entries(counts).filter(([, n]) => n > 0).map(([k, n]) => `${n} ${k}`)
      const text = `Exported ${parts.join(', ') || 'data'} (${sizeKB} KB)${summary.encrypted ? ' • password-protected' : ''}`
      showAppDataStatus('ok', text, 10000)
    } catch (err) {
      showAppDataStatus('err', `Export failed: ${err?.message || err}`)
    } finally {
      setAppDataBusy(false)
    }
  }

  const handleImportClick = async () => {
    try {
      const path = await SelectImportPath()
      if (!path) return
      setAppDataBusy(true)
      const preview = await ImportAllDataPeek(path, '')
      setAppDataBusy(false)
      setImportPrompt({ path, preview, password: '', mode: 'replace' })
    } catch (err) {
      setAppDataBusy(false)
      showAppDataStatus('err', `Cannot read archive: ${err?.message || err}`)
    }
  }

  const refreshImportPreview = async (password) => {
    // Re-peek after the user enters a password so we can show counts.
    try {
      const preview = await ImportAllDataPeek(importPrompt.path, password)
      setImportPrompt({ ...importPrompt, preview, password })
    } catch (err) {
      showAppDataStatus('err', `Decrypt failed: ${err?.message || err}`)
    }
  }

  const runImport = async () => {
    const { path, password, mode } = importPrompt
    setImportPrompt(null)
    setAppDataBusy(true)
    setAppDataStatus(null)
    try {
      await ImportAllData(path, password || '', mode)
      showAppDataStatus('ok', 'Import staged. Restarting Eclipse to apply…', 0)
      // Give the UI ~1s to show the restart message, then trigger the restart.
      setTimeout(() => {
        RestartApp().catch(e => showAppDataStatus('err', `Restart failed: ${e?.message || e}`))
      }, 1000)
    } catch (err) {
      setAppDataBusy(false)
      showAppDataStatus('err', `Import failed: ${err?.message || err}`)
    }
  }

  // IMAP selection state
  const [selectedImap, setSelectedImap] = useState(new Set())
  const [lastSelectedImapIndex, setLastSelectedImapIndex] = useState(null)
  const [imapContextMenu, setImapContextMenu] = useState(null)
  const [dialog, setDialog] = useState(null)

  const tabs = [
    { id: 'general', name: 'General', icon: SettingsIcon },
    { id: 'webhooks', name: 'Webhooks', icon: Bell },
    { id: 'email', name: 'Email / IMAP', icon: Mail },
    { id: 'sounds', name: 'Sounds', icon: Volume2 },
    { id: 'experimental', name: 'Experimental', icon: FlaskConical },
  ]

  // Load webhook config and bot settings on mount
  useEffect(() => {
    const loadWebhookConfig = async () => {
      try {
        const config = await GetWebhookConfig()
        if (config) {
          setWebhookURL(config.url || '')
          setWebhookEnabled(config.enabled || false)
        }
      } catch (err) {
        console.error('Failed to load webhook config:', err)
      }
    }
    const loadBotSettings = async () => {
      try {
        const settings = await GetBotSettings()
        if (settings) {
          setBotSettings(settings)
        }
      } catch (err) {
        console.error('Failed to load bot settings:', err)
      }
    }
    loadWebhookConfig()
    loadBotSettings()
    loadIMAPAccounts()
  }, [])

  const handleImapClick = (account, index, event) => {
    if (event.ctrlKey || event.metaKey) {
      setSelectedImap(prev => {
        const next = new Set(prev)
        if (next.has(account.id)) next.delete(account.id)
        else next.add(account.id)
        return next
      })
      setLastSelectedImapIndex(index)
    } else if (event.shiftKey && lastSelectedImapIndex !== null) {
      const start = Math.min(lastSelectedImapIndex, index)
      const end = Math.max(lastSelectedImapIndex, index)
      const rangeIds = paginatedImapAccounts.slice(start, end + 1).map(a => a.id)
      setSelectedImap(prev => new Set([...prev, ...rangeIds]))
    } else {
      if (selectedImap.size === 1 && selectedImap.has(account.id)) {
        setSelectedImap(new Set())
        setLastSelectedImapIndex(null)
      } else {
        setSelectedImap(new Set([account.id]))
        setLastSelectedImapIndex(index)
      }
    }
  }

  const loadIMAPAccounts = async () => {
    try {
      const accounts = await GetIMAPAccounts()
      setImapAccounts(accounts || [])
    } catch (err) {
      console.error('Failed to load IMAP accounts:', err)
    }
  }

  const handleSaveWebhook = async () => {
    if (!webhookURL.trim()) {
      setMessage({ type: 'error', text: 'Webhook URL is required' })
      return
    }

    setIsSaving(true)
    setMessage({ type: '', text: '' })
    try {
      await SaveWebhook(webhookURL, webhookEnabled)
      setMessage({ type: 'success', text: 'Webhook saved successfully!' })
      setTimeout(() => setMessage({ type: '', text: '' }), 3000)
    } catch (err) {
      setMessage({ type: 'error', text: `Failed to save webhook: ${err}` })
    } finally {
      setIsSaving(false)
    }
  }

  const handleTestWebhook = async () => {
    if (!webhookURL.trim()) {
      setMessage({ type: 'error', text: 'Webhook URL is required' })
      return
    }

    if (!webhookEnabled) {
      setMessage({ type: 'error', text: 'Enable webhook before testing' })
      return
    }

    setIsTesting(true)
    setMessage({ type: '', text: '' })
    try {
      await TestWebhook(webhookURL)
      setMessage({ type: 'success', text: 'Test message sent to Discord!' })
      setTimeout(() => setMessage({ type: '', text: '' }), 3000)
    } catch (err) {
      setMessage({ type: 'error', text: `Failed to send test: ${err}` })
    } finally {
      setIsTesting(false)
    }
  }

  const handleAddIMAP = async () => {
    if (!imapEmail.trim() || !imapPassword.trim()) {
      setMessage({ type: 'error', text: 'Email and password are required' })
      return
    }
    if (imapProvider === 'custom' && !imapHost.trim()) {
      setMessage({ type: 'error', text: 'IMAP host is required for custom provider' })
      return
    }

    setImapAdding(true)
    setMessage({ type: '', text: '' })
    try {
      const host = imapProvider === 'custom' ? imapHost : IMAP_PRESETS[imapProvider].host
      const port = imapProvider === 'custom' ? imapPort : IMAP_PRESETS[imapProvider].port
      const result = await AddIMAPAccount(imapProvider, imapEmail, imapPassword, host, port)
      if (result && result.status === 'error') {
        setMessage({ type: 'error', text: `Added but connection failed: ${result.last_error}` })
      } else {
        setMessage({ type: 'success', text: 'IMAP account added successfully!' })
      }
      setImapEmail('')
      setImapPassword('')
      setImapHost('')
      setImapPort(993)
      await loadIMAPAccounts()
      setTimeout(() => setMessage({ type: '', text: '' }), 3000)
    } catch (err) {
      setMessage({ type: 'error', text: `Failed to add IMAP account: ${err}` })
    } finally {
      setImapAdding(false)
    }
  }

  const handleRemoveIMAP = async (id) => {
    try {
      await RemoveIMAPAccount(id)
      await loadIMAPAccounts()
    } catch (err) {
      console.error('Failed to remove IMAP account:', err)
    }
  }

  const handleToggleIMAP = async (id, enabled) => {
    try {
      await ToggleIMAPAccount(id, enabled)
      await loadIMAPAccounts()
    } catch (err) {
      console.error('Failed to toggle IMAP account:', err)
    }
  }

  const handleTestIMAP = async (id) => {
    setImapTestingId(id)
    try {
      await TestIMAPAccount(id)
      await loadIMAPAccounts()
    } catch (err) {
      console.error('Failed to test IMAP account:', err)
    } finally {
      setImapTestingId(null)
    }
  }

  const handleImportIMAP = async () => {
    if (!imapImportText.trim()) {
      setMessage({ type: 'error', text: 'Please enter email:password lines' })
      return
    }

    setImapImporting(true)
    setImapImportResults(null)
    setMessage({ type: '', text: '' })
    try {
      const results = await ImportIMAPAccounts(imapImportProvider, imapImportText)
      setImapImportResults(results)
      const success = results.filter(r => r.success).length
      const failed = results.filter(r => !r.success).length
      setMessage({ type: success > 0 ? 'success' : 'error', text: `Imported: ${success} connected, ${failed} failed` })
      if (success > 0) setImapImportText('')
      await loadIMAPAccounts()
      setTimeout(() => setMessage({ type: '', text: '' }), 5000)
    } catch (err) {
      setMessage({ type: 'error', text: `Import failed: ${err}` })
    } finally {
      setImapImporting(false)
    }
  }

  // Paginated IMAP accounts
  const totalImapPages = Math.ceil(imapAccounts.length / IMAP_PAGE_SIZE)
  const paginatedImapAccounts = imapAccounts.slice(imapPage * IMAP_PAGE_SIZE, (imapPage + 1) * IMAP_PAGE_SIZE)

  const providerLabel = (p) => ({ gmail: 'Gmail', icloud: 'iCloud', yahoo: 'Yahoo', custom: 'Custom' }[p] || p)

  return (
    <div className="h-full flex flex-col">
      {/* Header */}
      <div className="px-6 py-4 border-b border-eclipse-border">
        <h2 className="text-lg font-semibold text-eclipse-text">Settings</h2>
        <p className="text-sm text-eclipse-text-secondary mt-0.5">
          Configure your application preferences
        </p>
      </div>

      {/* Tabs */}
      <div className="px-6 border-b border-eclipse-border">
        <div className="flex space-x-1">
          {tabs.map((tab) => {
            const Icon = tab.icon
            return (
              <button
                key={tab.id}
                onClick={() => setActiveTab(tab.id)}
                className={`flex items-center space-x-2 px-4 py-3 text-sm font-medium transition-all ${
                  activeTab === tab.id
                    ? 'text-eclipse-text border-b-2 border-eclipse-purple'
                    : 'text-eclipse-text-secondary hover:text-eclipse-text'
                }`}
              >
                <Icon className="w-4 h-4" strokeWidth={2} />
                <span>{tab.name}</span>
              </button>
            )
          })}
        </div>
      </div>

      {/* Content */}
      <div className="flex-1 overflow-auto p-6">
        {activeTab === 'general' && (
          <div className="max-w-4xl space-y-6">
            <div className="bg-eclipse-card border border-eclipse-border rounded-2xl p-6">
              <div className="mb-6">
                <h3 className="text-lg font-semibold text-eclipse-text mb-2">Default Browser</h3>
                <p className="text-sm text-eclipse-text-secondary">
                  Browser executable used for OTP login. Leave empty to auto-detect Chrome.
                </p>
              </div>

              <div className="flex gap-3">
                <input
                  type="text"
                  value={botSettings?.default_browser_path || ''}
                  onChange={(e) => setBotSettings({ ...botSettings, default_browser_path: e.target.value })}
                  placeholder="Auto-detect (Chrome)"
                  className="flex-1 bg-eclipse-slate border border-eclipse-border rounded-lg px-4 py-2.5 text-sm text-eclipse-text placeholder-eclipse-text-secondary/50 focus:border-eclipse-purple focus:outline-none focus:ring-2 focus:ring-eclipse-purple/20 transition-all"
                />
                <button
                  onClick={async () => {
                    try {
                      const path = await SelectBrowserExecutable()
                      if (path) {
                        const updated = { ...botSettings, default_browser_path: path }
                        setBotSettings(updated)
                        await SaveBotSettings(updated)
                      }
                    } catch (err) {
                      console.error('Failed to select browser:', err)
                    }
                  }}
                  className="flex items-center gap-2 px-4 py-2 border border-eclipse-border text-eclipse-text hover:bg-eclipse-purple/10 hover:border-eclipse-purple rounded-lg transition-all"
                >
                  <FolderOpen className="w-4 h-4" strokeWidth={2} />
                  <span>Browse</span>
                </button>
                <button
                  onClick={async () => {
                    if (!botSettings) return
                    try {
                      await SaveBotSettings(botSettings)
                      setMessage({ type: 'success', text: 'Browser path saved!' })
                      setTimeout(() => setMessage({ type: '', text: '' }), 3000)
                    } catch (err) {
                      setMessage({ type: 'error', text: `Failed to save: ${err}` })
                    }
                  }}
                  className="flex items-center gap-2 px-4 py-2 bg-eclipse-purple hover:bg-eclipse-purple-dark text-white rounded-lg shadow-sm transition-all duration-200"
                >
                  <Save className="w-4 h-4" strokeWidth={2} />
                  <span>Save</span>
                </button>
              </div>
            </div>

            {/* Startup Animation */}
            <div className="bg-eclipse-card border border-eclipse-border rounded-2xl p-6">
              <div className="flex items-center justify-between">
                <div>
                  <h3 className="text-sm font-semibold text-eclipse-text">Startup Animation</h3>
                  <p className="text-xs text-eclipse-text-secondary mt-0.5">
                    Show the eclipse animation when the app starts
                  </p>
                </div>
                <label className="flex items-center gap-2.5 cursor-pointer select-none">
                  <span className="text-xs text-eclipse-text-secondary">{skipIntro ? 'Off' : 'On'}</span>
                  <button
                    onClick={() => {
                      const next = !skipIntro
                      setSkipIntro(next)
                      localStorage.setItem('eclipse_skip_intro', next ? 'true' : 'false')
                    }}
                    className={`relative w-10 h-5 rounded-full transition-colors ${
                      !skipIntro ? 'bg-eclipse-purple' : 'bg-eclipse-border'
                    }`}
                  >
                    <span className={`absolute top-0.5 left-0.5 w-4 h-4 bg-white rounded-full transition-transform ${
                      !skipIntro ? 'translate-x-5' : ''
                    }`} />
                  </button>
                </label>
              </div>
            </div>

            {/* Accent Color */}
            <div className="bg-eclipse-card border border-eclipse-border rounded-2xl p-6">
              <div className="flex items-center justify-between">
                <div>
                  <h3 className="text-sm font-semibold text-eclipse-text">Accent Color</h3>
                  <p className="text-xs text-eclipse-text-secondary mt-0.5">
                    Customize the app's accent color
                  </p>
                </div>
                <div className="flex items-center gap-3">
                  {/* Preset swatches */}
                  {[
                    { color: '#9333EA', name: 'Purple' },
                    { color: '#3B82F6', name: 'Blue' },
                    { color: '#10B981', name: 'Green' },
                    { color: '#EF4444', name: 'Red' },
                    { color: '#F59E0B', name: 'Amber' },
                    { color: '#EC4899', name: 'Pink' },
                    { color: '#06B6D4', name: 'Cyan' },
                  ].map((preset) => (
                    <button
                      key={preset.color}
                      onClick={() => {
                        setAccentColor(preset.color)
                        applyAccentColor(preset.color)
                        localStorage.setItem('eclipse_accent_color', preset.color)
                      }}
                      className={`w-6 h-6 rounded-full transition-all ${
                        accentColor === preset.color ? 'ring-2 ring-white ring-offset-2 ring-offset-eclipse-bg-card scale-110' : 'hover:scale-110'
                      }`}
                      style={{ backgroundColor: preset.color }}
                      title={preset.name}
                    />
                  ))}
                  {/* Custom color picker */}
                  <label className="relative cursor-pointer" title="Custom color">
                    <div
                      className={`w-6 h-6 rounded-full border-2 border-dashed border-eclipse-border hover:border-eclipse-text-secondary transition-colors overflow-hidden ${
                        !['#9333EA','#3B82F6','#10B981','#EF4444','#F59E0B','#EC4899','#06B6D4'].includes(accentColor) ? 'ring-2 ring-white ring-offset-2 ring-offset-eclipse-bg-card' : ''
                      }`}
                      style={{ backgroundColor: !['#9333EA','#3B82F6','#10B981','#EF4444','#F59E0B','#EC4899','#06B6D4'].includes(accentColor) ? accentColor : 'transparent' }}
                    />
                    <input
                      type="color"
                      value={accentColor}
                      onChange={(e) => {
                        setAccentColor(e.target.value)
                        applyAccentColor(e.target.value)
                        localStorage.setItem('eclipse_accent_color', e.target.value)
                      }}
                      className="absolute inset-0 w-full h-full opacity-0 cursor-pointer"
                    />
                  </label>
                </div>
              </div>
            </div>

            {/* Updates */}
            <div className="bg-eclipse-card border border-eclipse-border rounded-2xl p-6">
              <div className="flex items-center justify-between gap-4">
                <div>
                  <h3 className="text-sm font-semibold text-eclipse-text">Updates</h3>
                  <p className="text-xs text-eclipse-text-secondary mt-0.5">
                    Manually poll the server for a new version. Useful if an update notification didn't reach this client.
                  </p>
                </div>
                <button
                  onClick={handleCheckForUpdates}
                  disabled={updateChecking}
                  className="flex items-center gap-2 px-4 py-2 bg-eclipse-purple hover:bg-eclipse-purple-dark disabled:opacity-50 disabled:cursor-not-allowed text-white rounded-lg shadow-sm transition-all duration-200 whitespace-nowrap"
                >
                  {updateChecking ? (
                    <>
                      <RefreshCw className="w-4 h-4 animate-spin" strokeWidth={2} />
                      <span>Checking…</span>
                    </>
                  ) : (
                    <>
                      <Download className="w-4 h-4" strokeWidth={2} />
                      <span>Check for updates</span>
                    </>
                  )}
                </button>
              </div>
              {updateResult && (
                <div className={`mt-4 p-3 rounded-lg border text-sm ${
                  updateResult.kind === 'up_to_date'
                    ? 'bg-eclipse-success/10 border-eclipse-success/30 text-eclipse-success'
                    : updateResult.kind === 'update_available'
                      ? 'bg-eclipse-purple/10 border-eclipse-purple/30 text-eclipse-purple-light'
                      : 'bg-eclipse-error/10 border-eclipse-error/30 text-eclipse-error'
                }`}>
                  {updateResult.text}
                </div>
              )}
            </div>

            {/* App Data */}
            <div className="bg-eclipse-card border border-eclipse-border rounded-2xl p-6">
              <div className="flex items-center justify-between gap-4">
                <div className="flex items-start gap-3">
                  <Database className="w-4 h-4 mt-0.5 text-eclipse-text-secondary" strokeWidth={2} />
                  <div>
                    <h3 className="text-sm font-semibold text-eclipse-text">App Data</h3>
                    <p className="text-xs text-eclipse-text-secondary mt-0.5">
                      Export all accounts, tasks, profiles, proxies and settings as a single <code className="text-[0.7rem] text-eclipse-text-dim">.eclipse</code> file.
                      Import on another Eclipse instance for a 1:1 copy. Your license stays on the destination machine.
                    </p>
                  </div>
                </div>
                <div className="flex gap-2 shrink-0">
                  <button
                    onClick={handleImportClick}
                    disabled={appDataBusy}
                    className="flex items-center gap-2 px-4 py-2 bg-eclipse-bg-card hover:bg-eclipse-slate disabled:opacity-50 disabled:cursor-not-allowed text-eclipse-text border border-eclipse-border rounded-lg transition-colors whitespace-nowrap"
                  >
                    <ArrowDownToLine className="w-4 h-4" strokeWidth={2} />
                    <span>Import</span>
                  </button>
                  <button
                    onClick={handleExportClick}
                    disabled={appDataBusy}
                    className="flex items-center gap-2 px-4 py-2 bg-eclipse-purple hover:bg-eclipse-purple-dark disabled:opacity-50 disabled:cursor-not-allowed text-white rounded-lg shadow-sm transition-colors whitespace-nowrap"
                  >
                    <ArrowUpFromLine className="w-4 h-4" strokeWidth={2} />
                    <span>Export</span>
                  </button>
                </div>
              </div>
              {appDataBusy && (
                <div className="mt-4 flex items-center gap-2 text-sm text-eclipse-text-secondary">
                  <RefreshCw className="w-4 h-4 animate-spin" strokeWidth={2} />
                  <span>Working…</span>
                </div>
              )}
              {appDataStatus && (
                <div className={`mt-4 p-3 rounded-lg border text-sm ${
                  appDataStatus.kind === 'ok'
                    ? 'bg-eclipse-success/10 border-eclipse-success/30 text-eclipse-success'
                    : 'bg-eclipse-error/10 border-eclipse-error/30 text-eclipse-error'
                }`}>
                  {appDataStatus.text}
                </div>
              )}
            </div>

            {message.text && (
              <div className={`p-4 rounded-lg border ${
                message.type === 'success'
                  ? 'bg-eclipse-success/10 border-eclipse-success/30 text-eclipse-success'
                  : 'bg-eclipse-error/10 border-eclipse-error/30 text-eclipse-error'
              }`}>
                <p className="text-sm font-medium">{message.text}</p>
              </div>
            )}
          </div>
        )}

        {activeTab === 'webhooks' && (
          <div className="max-w-4xl space-y-6">
            {/* Notification Message */}
            {message.text && (
              <div className={`p-4 rounded-lg border ${
                message.type === 'success'
                  ? 'bg-eclipse-success/10 border-eclipse-success/30 text-eclipse-success'
                  : 'bg-eclipse-error/10 border-eclipse-error/30 text-eclipse-error'
              }`}>
                <p className="text-sm font-medium">{message.text}</p>
              </div>
            )}

            <div className="bg-eclipse-card border border-eclipse-border rounded-2xl p-6">
              <div className="mb-6">
                <h3 className="text-lg font-semibold text-eclipse-text mb-2">Discord Webhook</h3>
                <p className="text-sm text-eclipse-text-secondary">
                  Configure Discord webhook for order notifications
                </p>
              </div>

              {/* Enable Toggle */}
              <div className="flex items-center justify-between mb-6 p-4 bg-eclipse-slate rounded-lg border border-eclipse-border">
                <div>
                  <p className="text-sm font-medium text-eclipse-text">Enable Webhook</p>
                  <p className="text-xs text-eclipse-text-secondary mt-1">
                    Send notifications to Discord
                  </p>
                </div>
                <button
                  onClick={() => setWebhookEnabled(!webhookEnabled)}
                  className={`relative w-12 h-6 rounded-full transition-colors ${
                    webhookEnabled ? 'bg-eclipse-success' : 'bg-eclipse-border'
                  }`}
                >
                  <span className={`absolute top-0.5 left-0.5 w-5 h-5 bg-white rounded-full transition-transform ${
                    webhookEnabled ? 'translate-x-6' : ''
                  }`} />
                </button>
              </div>

              {/* Webhook URL Input */}
              <div className="mb-6">
                <label className="text-xs font-semibold text-eclipse-text-secondary uppercase tracking-wide mb-2 block">
                  Webhook URL
                </label>
                <input
                  type="text"
                  value={webhookURL}
                  onChange={(e) => setWebhookURL(e.target.value)}
                  placeholder="https://discord.com/api/webhooks/..."
                  className="w-full bg-eclipse-slate border border-eclipse-border rounded-lg px-4 py-2.5 text-sm text-eclipse-text placeholder-eclipse-text-secondary/50 focus:border-eclipse-purple focus:outline-none focus:ring-2 focus:ring-eclipse-purple/20 transition-all"
                />
              </div>

              {/* Action Buttons */}
              <div className="flex gap-3">
                <button
                  onClick={handleSaveWebhook}
                  disabled={!webhookURL.trim() || isSaving}
                  className="flex items-center gap-2 px-4 py-2 bg-eclipse-purple hover:bg-eclipse-purple-dark text-white rounded-lg shadow-sm transition-all duration-200 disabled:opacity-50 disabled:cursor-not-allowed"
                >
                  <Save className="w-4 h-4" strokeWidth={2} />
                  <span>{isSaving ? 'Saving...' : 'Save Webhook'}</span>
                </button>

                <button
                  onClick={handleTestWebhook}
                  disabled={!webhookURL.trim() || !webhookEnabled || isTesting}
                  className="flex items-center gap-2 px-4 py-2 border border-eclipse-border text-eclipse-text hover:bg-eclipse-purple/10 hover:border-eclipse-purple rounded-lg transition-all disabled:opacity-50 disabled:cursor-not-allowed"
                >
                  <Zap className="w-4 h-4" strokeWidth={2} />
                  <span>{isTesting ? 'Testing...' : 'Test Webhook'}</span>
                </button>
              </div>
            </div>
          </div>
        )}

        {activeTab === 'email' && (
          <div className="h-full flex flex-col min-h-0">
            {/* Notification Message */}
            {message.text && (
              <div className={`mb-3 p-3 rounded-lg border ${
                message.type === 'success'
                  ? 'bg-eclipse-success/10 border-eclipse-success/30 text-eclipse-success'
                  : 'bg-eclipse-error/10 border-eclipse-error/30 text-eclipse-error'
              }`}>
                <p className="text-sm font-medium">{message.text}</p>
              </div>
            )}

            <div className="flex-1 flex gap-4 min-h-0">
              {/* Left — Add + Import forms */}
              <div className="w-[340px] shrink-0 flex flex-col gap-4 overflow-auto min-h-0">
                {/* Add IMAP Account */}
                <div className="bg-eclipse-card border border-eclipse-border rounded-xl p-4">
                  <h3 className="text-sm font-semibold text-eclipse-text mb-1">Add IMAP Account</h3>
                  <p className="text-xs text-eclipse-text-secondary mb-3">
                    Connect email accounts for automatic OTP fetching
                  </p>

                  {/* Provider Selector */}
                  <div className="flex gap-1.5 mb-3">
                    {['gmail', 'icloud', 'yahoo', 'custom'].map((p) => (
                      <button
                        key={p}
                        onClick={() => setImapProvider(p)}
                        className={`px-2.5 py-1 text-xs rounded-lg border transition-all ${
                          imapProvider === p
                            ? 'bg-eclipse-purple/20 border-eclipse-purple text-eclipse-text'
                            : 'bg-eclipse-slate border-eclipse-border text-eclipse-text-secondary hover:border-eclipse-purple/50'
                        }`}
                      >
                        {providerLabel(p)}
                      </button>
                    ))}
                  </div>

                  {/* Email + Password */}
                  <div className="space-y-2 mb-2">
                    <input
                      type="text"
                      value={imapEmail}
                      onChange={(e) => setImapEmail(e.target.value)}
                      placeholder="Email"
                      className="w-full bg-eclipse-slate border border-eclipse-border rounded-lg px-3 py-2 text-sm text-eclipse-text placeholder-eclipse-text-secondary/50 focus:border-eclipse-purple focus:outline-none transition-all"
                    />
                    <input
                      type="password"
                      value={imapPassword}
                      onChange={(e) => setImapPassword(e.target.value)}
                      placeholder="App password"
                      className="w-full bg-eclipse-slate border border-eclipse-border rounded-lg px-3 py-2 text-sm text-eclipse-text placeholder-eclipse-text-secondary/50 focus:border-eclipse-purple focus:outline-none transition-all"
                    />
                  </div>

                  {/* Custom host/port */}
                  {imapProvider === 'custom' && (
                    <div className="grid grid-cols-3 gap-2 mb-2">
                      <input
                        type="text"
                        value={imapHost}
                        onChange={(e) => setImapHost(e.target.value)}
                        placeholder="IMAP host"
                        className="col-span-2 bg-eclipse-slate border border-eclipse-border rounded-lg px-3 py-2 text-sm text-eclipse-text placeholder-eclipse-text-secondary/50 focus:border-eclipse-purple focus:outline-none transition-all"
                      />
                      <input
                        type="number"
                        value={imapPort}
                        onChange={(e) => setImapPort(parseInt(e.target.value) || 993)}
                        placeholder="993"
                        className="bg-eclipse-slate border border-eclipse-border rounded-lg px-3 py-2 text-sm text-eclipse-text placeholder-eclipse-text-secondary/50 focus:border-eclipse-purple focus:outline-none transition-all"
                      />
                    </div>
                  )}

                  <button
                    onClick={handleAddIMAP}
                    disabled={imapAdding || !imapEmail.trim() || !imapPassword.trim()}
                    className="flex items-center gap-1.5 px-3 py-1.5 text-xs bg-eclipse-purple hover:bg-eclipse-purple-dark text-white rounded-lg transition-colors disabled:opacity-50 disabled:cursor-not-allowed"
                  >
                    <Plus className="w-3.5 h-3.5" strokeWidth={2} />
                    <span>{imapAdding ? 'Adding...' : 'Add Account'}</span>
                  </button>
                </div>

                {/* Mass Import */}
                <div className="bg-eclipse-card border border-eclipse-border rounded-xl p-4">
                  <h3 className="text-sm font-semibold text-eclipse-text mb-1">Mass Import</h3>
                  <p className="text-xs text-eclipse-text-secondary mb-3">
                    One per line: <span className="font-mono text-eclipse-text-dim">email:password</span>
                  </p>

                  <div className="flex gap-1.5 mb-3">
                    {['gmail', 'icloud', 'yahoo', 'custom'].map((p) => (
                      <button
                        key={p}
                        onClick={() => setImapImportProvider(p)}
                        className={`px-2.5 py-1 text-xs rounded-lg border transition-all ${
                          imapImportProvider === p
                            ? 'bg-eclipse-purple/20 border-eclipse-purple text-eclipse-text'
                            : 'bg-eclipse-slate border-eclipse-border text-eclipse-text-secondary hover:border-eclipse-purple/50'
                        }`}
                      >
                        {providerLabel(p)}
                      </button>
                    ))}
                  </div>

                  <textarea
                    value={imapImportText}
                    onChange={(e) => setImapImportText(e.target.value)}
                    placeholder={'user1@gmail.com:pass1\nuser2@gmail.com:pass2'}
                    rows={3}
                    className="w-full bg-eclipse-slate border border-eclipse-border rounded-lg px-3 py-2 text-xs text-eclipse-text placeholder-eclipse-text-secondary/40 focus:border-eclipse-purple focus:outline-none transition-all font-mono mb-3 resize-none"
                  />

                  {/* Import Results */}
                  {imapImportResults && (
                    <div className="mb-3 max-h-24 overflow-auto rounded-lg border border-eclipse-border bg-eclipse-slate p-2 space-y-0.5">
                      {imapImportResults.map((r, i) => (
                        <div key={i} className="flex items-center gap-1.5 text-[0.6875rem]">
                          {r.success ? (
                            <CheckCircle className="w-3 h-3 text-eclipse-success flex-shrink-0" />
                          ) : (
                            <XCircle className="w-3 h-3 text-eclipse-error flex-shrink-0" />
                          )}
                          <span className="text-eclipse-text-secondary truncate">{r.email}</span>
                          {r.error && <span className="text-eclipse-error truncate">{r.error}</span>}
                        </div>
                      ))}
                    </div>
                  )}

                  <button
                    onClick={handleImportIMAP}
                    disabled={imapImporting || !imapImportText.trim()}
                    className="flex items-center gap-1.5 px-3 py-1.5 text-xs bg-eclipse-purple hover:bg-eclipse-purple-dark text-white rounded-lg transition-colors disabled:opacity-50 disabled:cursor-not-allowed"
                  >
                    <Upload className="w-3.5 h-3.5" strokeWidth={2} />
                    <span>{imapImporting ? 'Importing...' : 'Import All'}</span>
                  </button>
                </div>
              </div>

              {/* Right — Account list */}
              <div className="flex-1 min-w-0 flex flex-col min-h-0" onClick={(e) => {
                setImapContextMenu(null)
                if (e.target === e.currentTarget) {
                  setSelectedImap(new Set())
                  setLastSelectedImapIndex(null)
                }
              }}>
                <div className="bg-eclipse-card border border-eclipse-border rounded-xl flex flex-col flex-1 min-h-0 overflow-hidden">
                  <div className="px-4 py-2.5 border-b border-eclipse-border flex items-center justify-between shrink-0">
                    <div className="flex items-center gap-2">
                      <span className="text-xs text-eclipse-text-dim">
                        {imapAccounts.length} total
                        {selectedImap.size > 0 && <> · <span className="text-eclipse-purple-light">{selectedImap.size} selected</span></>}
                      </span>
                    </div>
                    {totalImapPages > 1 && (
                      <div className="flex items-center gap-2">
                        <button
                          onClick={() => setImapPage(Math.max(0, imapPage - 1))}
                          disabled={imapPage === 0}
                          className="p-1 rounded-lg border border-eclipse-border text-eclipse-text-secondary hover:text-eclipse-text hover:border-eclipse-purple/50 disabled:opacity-30 transition-all"
                        >
                          <ChevronLeft className="w-3.5 h-3.5" />
                        </button>
                        <span className="text-xs text-eclipse-text-secondary">
                          {imapPage + 1} / {totalImapPages}
                        </span>
                        <button
                          onClick={() => setImapPage(Math.min(totalImapPages - 1, imapPage + 1))}
                          disabled={imapPage >= totalImapPages - 1}
                          className="p-1 rounded-lg border border-eclipse-border text-eclipse-text-secondary hover:text-eclipse-text hover:border-eclipse-purple/50 disabled:opacity-30 transition-all"
                        >
                          <ChevronRight className="w-3.5 h-3.5" />
                        </button>
                      </div>
                    )}
                  </div>

                  {imapAccounts.length === 0 ? (
                    <div className="flex-1 flex items-center justify-center">
                      <div className="text-center">
                        <Mail className="w-8 h-8 text-eclipse-text-dim mx-auto mb-2" strokeWidth={1.5} />
                        <p className="text-sm text-eclipse-text-secondary">No IMAP accounts</p>
                        <p className="text-xs text-eclipse-text-dim mt-0.5">Add an account to enable automatic OTP fetching</p>
                      </div>
                    </div>
                  ) : (
                    <div className="flex-1 overflow-auto min-h-0">
                      <table className="w-full">
                        <thead className="bg-eclipse-bg-elevated sticky top-0">
                          <tr>
                            <th className="px-4 py-2 text-left text-[0.6875rem] font-medium text-eclipse-text-dim uppercase tracking-wider">Email</th>
                            <th className="px-4 py-2 text-left text-[0.6875rem] font-medium text-eclipse-text-dim uppercase tracking-wider">Provider</th>
                            <th className="px-4 py-2 text-left text-[0.6875rem] font-medium text-eclipse-text-dim uppercase tracking-wider">Status</th>
                            <th className="px-4 py-2 text-left text-[0.6875rem] font-medium text-eclipse-text-dim uppercase tracking-wider">Enabled</th>
                          </tr>
                        </thead>
                        <tbody>
                          {paginatedImapAccounts.map((account, index) => (
                            <tr
                              key={account.id}
                              className={`border-t border-eclipse-border transition-colors cursor-pointer select-none ${
                                selectedImap.has(account.id)
                                  ? 'bg-eclipse-purple/10'
                                  : 'hover:bg-eclipse-bg-card'
                              }`}
                              onClick={(e) => {
                                if (e.target.tagName !== 'BUTTON' && !e.target.closest('button')) {
                                  handleImapClick(account, index, e)
                                }
                              }}
                              onContextMenu={(e) => {
                                e.preventDefault()
                                if (!selectedImap.has(account.id)) {
                                  setSelectedImap(new Set([account.id]))
                                  setLastSelectedImapIndex(index)
                                }
                                setImapContextMenu({ x: e.clientX, y: e.clientY })
                              }}
                            >
                              <td className="px-4 py-2.5 text-[0.8125rem] font-medium text-eclipse-text truncate max-w-[200px]">{account.email}</td>
                              <td className="px-4 py-2.5">
                                <span className="px-1.5 py-0.5 text-[0.625rem] bg-eclipse-purple/15 text-eclipse-purple-light rounded-full">
                                  {providerLabel(account.provider)}
                                </span>
                              </td>
                              <td className="px-4 py-2.5">
                                <span className={`inline-flex items-center gap-1.5 text-[0.75rem] ${
                                  account.status === 'connected' ? 'text-eclipse-success' :
                                  account.status === 'error' ? 'text-eclipse-error' :
                                  'text-eclipse-text-dim'
                                }`}>
                                  <span className={`w-1.5 h-1.5 rounded-full ${
                                    account.status === 'connected' ? 'bg-eclipse-success' :
                                    account.status === 'error' ? 'bg-eclipse-error' :
                                    'bg-eclipse-text-dim'
                                  }`} />
                                  {account.status === 'connected' ? 'Connected' :
                                   account.status === 'error' ? 'Error' : 'Untested'}
                                </span>
                              </td>
                              <td className="px-4 py-2.5">
                                <span className={`text-[0.75rem] ${account.enabled ? 'text-eclipse-success' : 'text-eclipse-text-dim'}`}>
                                  {account.enabled ? 'On' : 'Off'}
                                </span>
                              </td>
                            </tr>
                          ))}
                        </tbody>
                      </table>
                    </div>
                  )}
                </div>
              </div>
            </div>
          </div>
        )}

        {activeTab === 'sounds' && (
          <div className="max-w-4xl space-y-5">
            <div className="mb-4">
              <h3 className="text-base font-semibold text-eclipse-text">Sound Notifications</h3>
              <p className="text-sm text-eclipse-text-secondary mt-0.5">
                Configure audio alerts for events
              </p>
            </div>

            <div className="bg-eclipse-card border border-eclipse-border rounded-2xl p-6">
              <div className="space-y-4">
                <div className="flex items-center justify-between py-3 border-b border-eclipse-border">
                  <div>
                    <span className="text-sm font-medium text-eclipse-text">Checkout Success</span>
                    <p className="text-xs text-eclipse-text-secondary mt-0.5">Play sound when checkout succeeds</p>
                  </div>
                  <label className="relative inline-flex items-center cursor-pointer">
                    <input type="checkbox" className="sr-only peer" defaultChecked />
                    <div className="w-11 h-6 bg-eclipse-border peer-focus:outline-none rounded-full peer peer-checked:after:translate-x-full peer-checked:after:border-white after:content-[''] after:absolute after:top-[2px] after:left-[2px] after:bg-white after:border-eclipse-border after:border after:rounded-full after:h-5 after:w-5 after:transition-all peer-checked:bg-eclipse-purple"></div>
                  </label>
                </div>

                <div className="flex items-center justify-between py-3 border-b border-eclipse-border">
                  <div>
                    <span className="text-sm font-medium text-eclipse-text">Checkout Decline</span>
                    <p className="text-xs text-eclipse-text-secondary mt-0.5">Play sound when checkout declines</p>
                  </div>
                  <label className="relative inline-flex items-center cursor-pointer">
                    <input type="checkbox" className="sr-only peer" />
                    <div className="w-11 h-6 bg-eclipse-border peer-focus:outline-none rounded-full peer peer-checked:after:translate-x-full peer-checked:after:border-white after:content-[''] after:absolute after:top-[2px] after:left-[2px] after:bg-white after:border-eclipse-border after:border after:rounded-full after:h-5 after:w-5 after:transition-all peer-checked:bg-eclipse-purple"></div>
                  </label>
                </div>

                <div className="flex items-center justify-between py-3">
                  <div>
                    <span className="text-sm font-medium text-eclipse-text">Task Error</span>
                    <p className="text-xs text-eclipse-text-secondary mt-0.5">Play sound when task encounters error</p>
                  </div>
                  <label className="relative inline-flex items-center cursor-pointer">
                    <input type="checkbox" className="sr-only peer" defaultChecked />
                    <div className="w-11 h-6 bg-eclipse-border peer-focus:outline-none rounded-full peer peer-checked:after:translate-x-full peer-checked:after:border-white after:content-[''] after:absolute after:top-[2px] after:left-[2px] after:bg-white after:border-eclipse-border after:border after:rounded-full after:h-5 after:w-5 after:transition-all peer-checked:bg-eclipse-purple"></div>
                  </label>
                </div>
              </div>
            </div>
          </div>
        )}

        {activeTab === 'experimental' && (
          <div className="max-w-4xl space-y-6">
            <div className="bg-eclipse-card border border-eclipse-border rounded-2xl p-6">
              <div className="mb-6">
                <h3 className="text-lg font-semibold text-eclipse-text mb-2">Experimental Features</h3>
                <p className="text-sm text-eclipse-text-secondary">
                  These features are experimental and may affect harvester behavior
                </p>
              </div>

              {/* Real Fingerprints Toggle */}
              <div className="flex items-center justify-between p-4 bg-eclipse-slate rounded-lg border border-eclipse-border">
                <div>
                  <p className="text-sm font-medium text-eclipse-text">Use Real Browser Fingerprints</p>
                  <p className="text-xs text-eclipse-text-secondary mt-1">
                    Use captured real browser fingerprints instead of randomly generated values.
                    Applies to OTP browser and login harvester.
                  </p>
                </div>
                <button
                  onClick={async () => {
                    if (!botSettings) return
                    const updated = { ...botSettings, use_experimental_fingerprints: !botSettings.use_experimental_fingerprints }
                    setBotSettings(updated)
                    try {
                      await SaveBotSettings(updated)
                    } catch (err) {
                      console.error('Failed to save bot settings:', err)
                      // Revert on error
                      setBotSettings(botSettings)
                    }
                  }}
                  className={`relative w-12 h-6 rounded-full transition-colors flex-shrink-0 ${
                    botSettings?.use_experimental_fingerprints ? 'bg-eclipse-success' : 'bg-eclipse-border'
                  }`}
                >
                  <span className={`absolute top-0.5 left-0.5 w-5 h-5 bg-white rounded-full transition-transform ${
                    botSettings?.use_experimental_fingerprints ? 'translate-x-6' : ''
                  }`} />
                </button>
              </div>

              {/* Minimal Stealth Toggle */}
              <div className="flex items-center justify-between p-4 bg-eclipse-slate rounded-lg border border-eclipse-border mt-4">
                <div>
                  <p className="text-sm font-medium text-eclipse-text">Minimal Stealth Mode</p>
                  <p className="text-xs text-eclipse-text-secondary mt-1">
                    Skip custom fingerprint overrides — use only browser-level stealth.
                    Enable this if OTP login is being blocked.
                  </p>
                </div>
                <button
                  onClick={async () => {
                    if (!botSettings) return
                    const updated = { ...botSettings, use_minimal_stealth: !botSettings.use_minimal_stealth }
                    setBotSettings(updated)
                    try {
                      await SaveBotSettings(updated)
                    } catch (err) {
                      console.error('Failed to save bot settings:', err)
                      setBotSettings(botSettings)
                    }
                  }}
                  className={`relative w-12 h-6 rounded-full transition-colors flex-shrink-0 ${
                    botSettings?.use_minimal_stealth ? 'bg-eclipse-success' : 'bg-eclipse-border'
                  }`}
                >
                  <span className={`absolute top-0.5 left-0.5 w-5 h-5 bg-white rounded-full transition-transform ${
                    botSettings?.use_minimal_stealth ? 'translate-x-6' : ''
                  }`} />
                </button>
              </div>

              {/* Shinobi Mode Toggle */}
              <div className="flex items-center justify-between p-4 bg-eclipse-slate rounded-lg border border-eclipse-border mt-4">
                <div>
                  <p className="text-sm font-medium text-eclipse-text">Shinobi Mode</p>
                  <p className="text-xs text-eclipse-text-secondary mt-1">
                    Hide OTP login browser windows. The browser runs invisibly in the background
                    — no window on screen or taskbar. Requires IMAP to be configured for automatic code entry.
                  </p>
                </div>
                <button
                  onClick={async () => {
                    if (!botSettings) return
                    const updated = { ...botSettings, shinobi_mode: !botSettings.shinobi_mode }
                    setBotSettings(updated)
                    try {
                      await SaveBotSettings(updated)
                    } catch (err) {
                      console.error('Failed to save bot settings:', err)
                      setBotSettings(botSettings)
                    }
                  }}
                  className={`relative w-12 h-6 rounded-full transition-colors flex-shrink-0 ${
                    botSettings?.shinobi_mode ? 'bg-eclipse-success' : 'bg-eclipse-border'
                  }`}
                >
                  <span className={`absolute top-0.5 left-0.5 w-5 h-5 bg-white rounded-full transition-transform ${
                    botSettings?.shinobi_mode ? 'translate-x-6' : ''
                  }`} />
                </button>
              </div>



            </div>
          </div>
        )}
      </div>

      {/* IMAP Right-Click Context Menu */}
      {imapContextMenu && (
        <div className="fixed z-50" style={{ left: imapContextMenu.x, top: imapContextMenu.y }}>
          <div className="bg-eclipse-bg-elevated border border-eclipse-border rounded-xl shadow-lg py-1 min-w-[150px]"
            onClick={() => setImapContextMenu(null)}
          >
            <button
              onClick={() => {
                Array.from(selectedImap).forEach(id => handleTestIMAP(id))
              }}
              className="w-full px-3 py-[5px] text-left text-[0.75rem] text-eclipse-text-secondary hover:text-eclipse-text hover:bg-eclipse-bg-card transition-colors"
            >
              Test{selectedImap.size > 1 ? ` (${selectedImap.size})` : ''}
            </button>
            <button
              onClick={async () => {
                for (const id of selectedImap) { await handleToggleIMAP(id, true) }
                setSelectedImap(new Set())
              }}
              className="w-full px-3 py-[5px] text-left text-[0.75rem] text-eclipse-text-secondary hover:text-eclipse-text hover:bg-eclipse-bg-card transition-colors"
            >
              Enable{selectedImap.size > 1 ? ` (${selectedImap.size})` : ''}
            </button>
            <button
              onClick={async () => {
                for (const id of selectedImap) { await handleToggleIMAP(id, false) }
                setSelectedImap(new Set())
              }}
              className="w-full px-3 py-[5px] text-left text-[0.75rem] text-eclipse-text-secondary hover:text-eclipse-text hover:bg-eclipse-bg-card transition-colors"
            >
              Disable{selectedImap.size > 1 ? ` (${selectedImap.size})` : ''}
            </button>
            <div className="h-px bg-eclipse-border my-1" />
            <button
              onClick={() => {
                const count = selectedImap.size
                setImapContextMenu(null)
                setDialog({
                  title: 'Delete IMAP Accounts',
                  message: `Delete ${count} account${count > 1 ? 's' : ''}? This cannot be undone.`,
                  confirmText: 'Delete',
                  variant: 'destructive',
                  onConfirm: async () => {
                    setDialog(null)
                    for (const id of selectedImap) { await RemoveIMAPAccount(id) }
                    await loadIMAPAccounts()
                    setSelectedImap(new Set())
                  }
                })
              }}
              className="w-full px-3 py-[5px] text-left text-[0.75rem] text-red-400/80 hover:text-red-400 hover:bg-red-500/10 transition-colors"
            >
              Delete{selectedImap.size > 1 ? ` (${selectedImap.size})` : ''}
            </button>
          </div>
        </div>
      )}
      {imapContextMenu && (
        <div className="fixed inset-0 z-40" onClick={() => setImapContextMenu(null)} onContextMenu={(e) => { e.preventDefault(); setImapContextMenu(null) }} />
      )}

      {dialog && <ConfirmDialog title={dialog.title} message={dialog.message} confirmText={dialog.confirmText} variant={dialog.variant} onConfirm={dialog.onConfirm} onCancel={() => setDialog(null)} />}

      {/* Export password dialog */}
      {exportPasswordPrompt && (
        <div className="fixed inset-0 bg-black/60 flex items-center justify-center z-50">
          <div className="bg-eclipse-bg-elevated rounded-2xl max-w-md w-full border border-eclipse-border shadow-lg flex flex-col">
            <div className="px-5 py-3 border-b border-eclipse-border">
              <h2 className="text-sm font-semibold text-eclipse-text">Encrypt export?</h2>
            </div>
            <div className="px-5 py-4 space-y-3">
              <p className="text-xs text-eclipse-text-secondary">
                Leave blank for a friction-free export (any Eclipse install can import it).
                Set a password to protect cards, CVVs, and session cookies — the destination
                will need the same password to import.
              </p>
              <input
                type={exportPasswordPrompt.showPw ? 'text' : 'password'}
                autoFocus
                placeholder="Password (optional)"
                value={exportPasswordPrompt.password}
                onChange={(e) => setExportPasswordPrompt({ ...exportPasswordPrompt, password: e.target.value })}
                className="w-full bg-eclipse-slate border border-eclipse-border rounded-lg px-3 py-2 text-sm text-eclipse-text focus:border-eclipse-purple focus:outline-none"
              />
              {exportPasswordPrompt.password && (
                <input
                  type={exportPasswordPrompt.showPw ? 'text' : 'password'}
                  placeholder="Confirm password"
                  value={exportPasswordPrompt.confirm}
                  onChange={(e) => setExportPasswordPrompt({ ...exportPasswordPrompt, confirm: e.target.value })}
                  className="w-full bg-eclipse-slate border border-eclipse-border rounded-lg px-3 py-2 text-sm text-eclipse-text focus:border-eclipse-purple focus:outline-none"
                />
              )}
              <label className="flex items-center gap-2 text-xs text-eclipse-text-secondary cursor-pointer">
                <input
                  type="checkbox"
                  checked={exportPasswordPrompt.showPw}
                  onChange={(e) => setExportPasswordPrompt({ ...exportPasswordPrompt, showPw: e.target.checked })}
                />
                Show password
              </label>
            </div>
            <div className="px-5 py-3 border-t border-eclipse-border flex gap-2 justify-end">
              <button
                onClick={() => setExportPasswordPrompt(null)}
                className="px-3 py-1.5 text-xs text-eclipse-text-secondary hover:text-eclipse-text bg-eclipse-bg-card border border-eclipse-border rounded-lg"
              >
                Cancel
              </button>
              <button
                onClick={() => {
                  const { path, password, confirm } = exportPasswordPrompt
                  if (password && password !== confirm) {
                    setDialog({ title: 'Passwords don\'t match', message: 'Please re-enter the confirmation.', confirmText: 'OK', onConfirm: () => setDialog(null) })
                    return
                  }
                  runExport(path, password)
                }}
                className="px-3 py-1.5 text-xs bg-eclipse-purple hover:bg-eclipse-purple-dark text-white rounded-lg"
              >
                {exportPasswordPrompt.password ? 'Export encrypted' : 'Export (no password)'}
              </button>
            </div>
          </div>
        </div>
      )}

      {/* Import preview dialog */}
      {importPrompt && (
        <div className="fixed inset-0 bg-black/60 flex items-center justify-center z-50">
          <div className="bg-eclipse-bg-elevated rounded-2xl max-w-md w-full border border-eclipse-border shadow-lg flex flex-col max-h-[85vh]">
            <div className="px-5 py-3 border-b border-eclipse-border">
              <h2 className="text-sm font-semibold text-eclipse-text">Import Eclipse data</h2>
            </div>
            <div className="px-5 py-4 space-y-3 overflow-auto">
              {importPrompt.preview?.encrypted && !importPrompt.preview?.counts && (
                <div className="space-y-2">
                  <p className="text-xs text-eclipse-text-secondary">
                    This archive is password-protected. Enter the export password to continue.
                  </p>
                  <input
                    type="password"
                    autoFocus
                    placeholder="Export password"
                    value={importPrompt.password}
                    onChange={(e) => setImportPrompt({ ...importPrompt, password: e.target.value })}
                    onKeyDown={(e) => { if (e.key === 'Enter') refreshImportPreview(importPrompt.password) }}
                    className="w-full bg-eclipse-slate border border-eclipse-border rounded-lg px-3 py-2 text-sm text-eclipse-text focus:border-eclipse-purple focus:outline-none"
                  />
                  <button
                    onClick={() => refreshImportPreview(importPrompt.password)}
                    className="w-full px-3 py-1.5 text-xs bg-eclipse-bg-card hover:bg-eclipse-slate text-eclipse-text border border-eclipse-border rounded-lg"
                  >
                    Decrypt
                  </button>
                </div>
              )}
              {importPrompt.preview?.counts && (
                <>
                  <p className="text-xs text-eclipse-text-secondary">
                    Archive exported {new Date(importPrompt.preview.exportedAt).toLocaleString()}
                    {importPrompt.preview.eclipseVersion && ` from Eclipse v${importPrompt.preview.eclipseVersion}`}.
                  </p>
                  <div className="bg-eclipse-slate rounded-lg p-3 text-xs text-eclipse-text">
                    <div className="font-semibold mb-1">Contents</div>
                    <ul className="space-y-0.5 text-eclipse-text-secondary">
                      {Object.entries(importPrompt.preview.counts || {}).filter(([, n]) => n > 0).map(([k, n]) => (
                        <li key={k}>{n} {k}</li>
                      ))}
                    </ul>
                  </div>
                  <div className="space-y-2">
                    <label className="flex items-start gap-2 text-xs cursor-pointer">
                      <input
                        type="radio"
                        name="importMode"
                        checked={importPrompt.mode === 'replace'}
                        onChange={() => setImportPrompt({ ...importPrompt, mode: 'replace' })}
                        className="mt-0.5"
                      />
                      <div>
                        <span className="font-semibold text-eclipse-text">Replace all (recommended for 1:1 copy)</span>
                        <div className="text-eclipse-text-secondary">Current data is backed up, archive contents fully replace it. Eclipse restarts to apply.</div>
                      </div>
                    </label>
                    <label className="flex items-start gap-2 text-xs cursor-pointer">
                      <input
                        type="radio"
                        name="importMode"
                        checked={importPrompt.mode === 'merge'}
                        onChange={() => setImportPrompt({ ...importPrompt, mode: 'merge' })}
                        className="mt-0.5"
                      />
                      <div>
                        <span className="font-semibold text-eclipse-text">Merge</span>
                        <div className="text-eclipse-text-secondary">Keep existing entities on ID collision; add new ones from the archive.</div>
                      </div>
                    </label>
                  </div>
                  {importPrompt.mode === 'replace' && (
                    <div className="bg-eclipse-error/10 border border-eclipse-error/30 rounded-lg p-2 text-xs text-eclipse-error">
                      Replace wipes your current accounts, tasks, profiles, proxies and settings.
                      Your license stays on this machine. Old data is kept in a backup folder next to the data dir.
                    </div>
                  )}
                  <div className="text-xs text-eclipse-text-dim">
                    Stop all tasks before continuing. Eclipse will restart automatically after staging.
                  </div>
                </>
              )}
            </div>
            <div className="px-5 py-3 border-t border-eclipse-border flex gap-2 justify-end">
              <button
                onClick={() => setImportPrompt(null)}
                className="px-3 py-1.5 text-xs text-eclipse-text-secondary hover:text-eclipse-text bg-eclipse-bg-card border border-eclipse-border rounded-lg"
              >
                Cancel
              </button>
              {importPrompt.preview?.counts && (
                <button
                  onClick={runImport}
                  className={`px-3 py-1.5 text-xs text-white rounded-lg ${
                    importPrompt.mode === 'replace'
                      ? 'bg-eclipse-error hover:bg-eclipse-error/80'
                      : 'bg-eclipse-purple hover:bg-eclipse-purple-dark'
                  }`}
                >
                  {importPrompt.mode === 'replace' ? 'Replace and restart' : 'Merge and restart'}
                </button>
              )}
            </div>
          </div>
        </div>
      )}
    </div>
  )
}

export default Settings
