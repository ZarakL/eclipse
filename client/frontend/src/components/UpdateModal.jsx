import { useState, useEffect, useRef } from 'react'
import { EventsOn } from '../../wailsjs/runtime/runtime'
import { DownloadAndInstallUpdate } from '../../wailsjs/go/main/App'
import { Download, AlertCircle } from 'lucide-react'

function UpdateModal() {
  const [updateInfo, setUpdateInfo] = useState(null)
  const [downloading, setDownloading] = useState(false)
  const [installing, setInstalling] = useState(false)
  const dismissedRef = useRef(false)

  useEffect(() => {
    EventsOn('update:available', (info) => {
      // Manual re-check from Settings clears any prior dismissal — otherwise
      // clicking "Check for updates" after dismissing would silently do nothing.
      if (info?.manual) {
        dismissedRef.current = false
      }
      if (!dismissedRef.current) {
        setUpdateInfo(info)
      }
    })

    EventsOn('update:downloading', () => {
      setDownloading(true)
      setInstalling(false)
    })

    EventsOn('update:installing', () => {
      setDownloading(false)
      setInstalling(true)
    })
  }, [])

  if (!updateInfo) return null

  const handleUpdate = async () => {
    try {
      await DownloadAndInstallUpdate()
    } catch (err) {
      alert('Update failed: ' + (err?.message || err))
      setDownloading(false)
      setInstalling(false)
    }
  }

  const handleLater = () => {
    if (updateInfo.required) {
      alert('This update is required. The bot cannot be used until updated.')
      return
    }
    dismissedRef.current = true
    setUpdateInfo(null)
  }

  return (
    <div className="fixed inset-0 bg-black/60 flex items-center justify-center z-50">
      <div className="bg-eclipse-bg-card rounded-lg p-6 max-w-md w-full border border-eclipse-border">
        {/* Header */}
        <div className="flex items-center gap-3 mb-4">
          <div className="p-3 bg-eclipse-purple/20 rounded-full">
            <Download className="w-6 h-6 text-eclipse-purple-light" />
          </div>
          <div>
            <h2 className="text-xl font-bold text-eclipse-text">Update Available</h2>
            <p className="text-eclipse-text-dim text-sm">Version {updateInfo.version}</p>
          </div>
        </div>

        {/* Required Warning */}
        {updateInfo.required && (
          <div className="bg-red-500/20 border border-red-500 p-3 rounded mb-4 flex items-start gap-2">
            <AlertCircle className="w-5 h-5 text-red-400 flex-shrink-0 mt-0.5" />
            <p className="text-red-400 text-sm">
              This update is required. The bot will not work until updated.
            </p>
          </div>
        )}

        {/* Changelog */}
        <div className="bg-eclipse-bg-elevated rounded p-4 mb-4">
          <p className="text-sm font-semibold text-eclipse-text-secondary mb-2">What's New:</p>
          <pre className="text-sm text-eclipse-text-dim whitespace-pre-wrap">{updateInfo.changelog}</pre>
        </div>

        {/* Progress */}
        {(downloading || installing) && (
          <div className="mb-4">
            <div className="flex items-center justify-center gap-3 text-eclipse-purple-light">
              <svg className="animate-spin h-5 w-5" xmlns="http://www.w3.org/2000/svg" fill="none" viewBox="0 0 24 24">
                <circle className="opacity-25" cx="12" cy="12" r="10" stroke="currentColor" strokeWidth="4"></circle>
                <path className="opacity-75" fill="currentColor" d="M4 12a8 8 0 018-8V0C5.373 0 0 5.373 0 12h4zm2 5.291A7.962 7.962 0 014 12H0c0 3.042 1.135 5.824 3 7.938l3-2.647z"></path>
              </svg>
              <span className="text-sm font-medium">
                {downloading ? 'Downloading update...' : 'Installing update...'}
              </span>
            </div>
            {installing && (
              <p className="text-eclipse-text-dim text-xs text-center mt-2">
                The app will restart automatically
              </p>
            )}
          </div>
        )}

        {/* Actions */}
        {!downloading && !installing && (
          <div className="flex gap-3">
            <button
              onClick={handleUpdate}
              className="flex-1 bg-eclipse-purple hover:bg-eclipse-purple-dark text-eclipse-text font-semibold py-3 rounded transition-colors flex items-center justify-center gap-2"
            >
              <Download className="w-4 h-4" />
              Update Now
            </button>
            {!updateInfo.required && (
              <button
                onClick={handleLater}
                className="flex-1 bg-eclipse-bg-card hover:bg-eclipse-bg-elevated text-eclipse-text font-semibold py-3 rounded transition-colors border border-eclipse-border"
              >
                Later
              </button>
            )}
          </div>
        )}

        {/* Info Text */}
        <p className="text-eclipse-text-dim text-xs text-center mt-4">
          {updateInfo.required ?
            'This update includes critical fixes and must be installed.' :
            'You can install this update later from Settings.'
          }
        </p>
      </div>
    </div>
  )
}

export default UpdateModal
