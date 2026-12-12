import { useState, useEffect } from 'react'
import { EventsOn } from '../../wailsjs/runtime/runtime'
import { SubmitLicenseKey } from '../../wailsjs/go/main/App'

function LicenseDialog() {
  const [licenseKey, setLicenseKey] = useState('')
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [resetMessage, setResetMessage] = useState('')

  // Listen for license reset event
  useEffect(() => {
    EventsOn('license:reset_required', (data) => {
      setResetMessage(data.error)
    })
  }, [])

  const handleSubmit = async (e) => {
    e.preventDefault()

    if (!licenseKey.trim()) {
      setError('Please enter a license key')
      return
    }

    setLoading(true)
    setError('')

    try {
      await SubmitLicenseKey(licenseKey.trim())
      // Success handled by EventsOn('license:validated')
    } catch (err) {
      setError(err.message || 'Invalid license key')
      setLoading(false)
    }
  }

  return (
    <div className="h-screen w-screen flex items-center justify-center bg-eclipse-bg">
      <div className="bg-eclipse-bg-card p-8 rounded-lg max-w-md w-full border border-eclipse-border">
        {/* Logo/Title */}
        <div className="text-center mb-6">
          <h1 className="text-4xl font-bold text-eclipse-text mb-2">Eclipse</h1>
          <p className="text-eclipse-text-dim">Enter your license key to continue</p>
        </div>

        {/* Form */}
        <form onSubmit={handleSubmit}>
          <div className="mb-4">
            <label htmlFor="license" className="block text-sm font-medium text-eclipse-text-secondary mb-2">
              License Key
            </label>
            <input
              id="license"
              type="text"
              value={licenseKey}
              onChange={(e) => setLicenseKey(e.target.value)}
              placeholder="mem_abc123xyz..."
              className="w-full bg-eclipse-bg-elevated border border-eclipse-border rounded px-4 py-3 text-eclipse-text placeholder-eclipse-text-dim focus:outline-none focus:border-eclipse-purple transition-colors"
              disabled={loading}
              autoFocus
            />
          </div>

          {/* Reset Warning Message */}
          {resetMessage && (
            <div className="bg-yellow-500/20 border border-yellow-500 p-3 rounded text-yellow-400 text-sm mb-4">
              {resetMessage}
            </div>
          )}

          {/* Error Message */}
          {error && (
            <div className="bg-red-500/20 border border-red-500 p-3 rounded text-red-400 text-sm mb-4">
              {error}
            </div>
          )}

          {/* Submit Button */}
          <button
            type="submit"
            disabled={loading || !licenseKey.trim()}
            className="w-full bg-eclipse-purple hover:bg-eclipse-purple-dark disabled:opacity-50 disabled:cursor-not-allowed text-eclipse-text font-semibold py-3 rounded transition-colors flex items-center justify-center"
          >
            {loading ? (
              <>
                <svg className="animate-spin -ml-1 mr-3 h-5 w-5 text-eclipse-text" xmlns="http://www.w3.org/2000/svg" fill="none" viewBox="0 0 24 24">
                  <circle className="opacity-25" cx="12" cy="12" r="10" stroke="currentColor" strokeWidth="4"></circle>
                  <path className="opacity-75" fill="currentColor" d="M4 12a8 8 0 018-8V0C5.373 0 0 5.373 0 12h4zm2 5.291A7.962 7.962 0 014 12H0c0 3.042 1.135 5.824 3 7.938l3-2.647z"></path>
                </svg>
                Validating...
              </>
            ) : (
              'Activate License'
            )}
          </button>
        </form>

        {/* Footer */}
        <div className="mt-6 text-center">
          <p className="text-eclipse-text-dim text-sm">
            Don't have a license?{' '}
            <a
              href="https://whop.com/eclipse"
              target="_blank"
              rel="noopener noreferrer"
              className="text-eclipse-purple-light hover:text-eclipse-purple transition-colors"
            >
              Purchase on Whop
            </a>
          </p>
        </div>

        {/* Help Text */}
        <div className="mt-4 text-center">
          <p className="text-eclipse-text-dim text-xs">
            Your license key can be found in your Whop dashboard
          </p>
        </div>
      </div>
    </div>
  )
}

export default LicenseDialog
