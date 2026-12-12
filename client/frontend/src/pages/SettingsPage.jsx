import React, { useState } from 'react'
import { Save, Bell, Lock, Palette, Zap, Database, Globe, Shield } from 'lucide-react'

function SettingsPage() {
  const [activeTab, setActiveTab] = useState('general')

  const tabs = [
    { id: 'general', name: 'General', icon: Zap },
    { id: 'notifications', name: 'Notifications', icon: Bell },
    { id: 'security', name: 'Security', icon: Lock },
    { id: 'appearance', name: 'Appearance', icon: Palette },
    { id: 'advanced', name: 'Advanced', icon: Database },
  ]

  const SettingItem = ({ label, description, children }) => (
    <div className="flex items-center justify-between py-4 border-b border-eclipse-border last:border-0">
      <div className="flex-1">
        <h4 className="text-sm font-medium text-eclipse-text">{label}</h4>
        {description && <p className="text-sm text-eclipse-text-dim mt-1">{description}</p>}
      </div>
      <div>{children}</div>
    </div>
  )

  const Toggle = ({ enabled, onChange }) => (
    <button
      onClick={() => onChange(!enabled)}
      className={`relative w-12 h-6 rounded-full transition-all ${
        enabled ? 'bg-eclipse-accent' : 'bg-eclipse-border'
      }`}
    >
      <div
        className={`absolute top-0.5 left-0.5 w-5 h-5 bg-white rounded-full transition-transform ${
          enabled ? 'transform translate-x-6' : ''
        }`}
      />
    </button>
  )

  const renderContent = () => {
    switch (activeTab) {
      case 'general':
        return (
          <div className="space-y-6">
            <div>
              <h3 className="text-lg font-bold text-eclipse-text mb-4">General Settings</h3>
              <div className="bg-eclipse-card border border-eclipse-border rounded-xl p-6 space-y-4">
                <SettingItem
                  label="Auto-start tasks on launch"
                  description="Automatically start all active tasks when the application launches"
                >
                  <Toggle enabled={true} onChange={() => {}} />
                </SettingItem>
                <SettingItem
                  label="Task retry attempts"
                  description="Number of times to retry a failed task"
                >
                  <input
                    type="number"
                    defaultValue="3"
                    className="w-20 px-3 py-2 bg-eclipse-dark border border-eclipse-border rounded-lg text-eclipse-text focus:outline-none focus:border-eclipse-accent"
                  />
                </SettingItem>
                <SettingItem
                  label="Default task delay"
                  description="Default delay between task actions (ms)"
                >
                  <input
                    type="number"
                    defaultValue="1000"
                    className="w-24 px-3 py-2 bg-eclipse-dark border border-eclipse-border rounded-lg text-eclipse-text focus:outline-none focus:border-eclipse-accent"
                  />
                </SettingItem>
                <SettingItem
                  label="Enable webhooks"
                  description="Send notifications to Discord/Slack on checkout success"
                >
                  <Toggle enabled={false} onChange={() => {}} />
                </SettingItem>
              </div>
            </div>

            <div>
              <h3 className="text-lg font-bold text-eclipse-text mb-4">Webhook Configuration</h3>
              <div className="bg-eclipse-card border border-eclipse-border rounded-xl p-6">
                <div className="space-y-4">
                  <div>
                    <label className="block text-sm font-medium text-eclipse-text mb-2">
                      Discord Webhook URL
                    </label>
                    <input
                      type="text"
                      placeholder="https://discord.com/api/webhooks/..."
                      className="w-full px-4 py-3 bg-eclipse-dark border border-eclipse-border rounded-lg text-eclipse-text placeholder-eclipse-text-dim focus:outline-none focus:border-eclipse-accent"
                    />
                  </div>
                  <div>
                    <label className="block text-sm font-medium text-eclipse-text mb-2">
                      Slack Webhook URL
                    </label>
                    <input
                      type="text"
                      placeholder="https://hooks.slack.com/services/..."
                      className="w-full px-4 py-3 bg-eclipse-dark border border-eclipse-border rounded-lg text-eclipse-text placeholder-eclipse-text-dim focus:outline-none focus:border-eclipse-accent"
                    />
                  </div>
                </div>
              </div>
            </div>
          </div>
        )

      case 'notifications':
        return (
          <div>
            <h3 className="text-lg font-bold text-eclipse-text mb-4">Notification Preferences</h3>
            <div className="bg-eclipse-card border border-eclipse-border rounded-xl p-6 space-y-4">
              <SettingItem
                label="Success notifications"
                description="Show notification when a task completes successfully"
              >
                <Toggle enabled={true} onChange={() => {}} />
              </SettingItem>
              <SettingItem
                label="Error notifications"
                description="Show notification when a task fails"
              >
                <Toggle enabled={true} onChange={() => {}} />
              </SettingItem>
              <SettingItem
                label="Sound alerts"
                description="Play sound on important events"
              >
                <Toggle enabled={false} onChange={() => {}} />
              </SettingItem>
              <SettingItem
                label="Desktop notifications"
                description="Show system notifications"
              >
                <Toggle enabled={true} onChange={() => {}} />
              </SettingItem>
            </div>
          </div>
        )

      case 'security':
        return (
          <div className="space-y-6">
            <div>
              <h3 className="text-lg font-bold text-eclipse-text mb-4">Security Settings</h3>
              <div className="bg-eclipse-card border border-eclipse-border rounded-xl p-6 space-y-4">
                <SettingItem
                  label="Encrypt stored data"
                  description="Encrypt sensitive data like passwords and tokens"
                >
                  <Toggle enabled={true} onChange={() => {}} />
                </SettingItem>
                <SettingItem
                  label="Auto-lock on idle"
                  description="Lock the application after period of inactivity"
                >
                  <Toggle enabled={false} onChange={() => {}} />
                </SettingItem>
                <SettingItem
                  label="Require password on launch"
                  description="Require password when starting the application"
                >
                  <Toggle enabled={false} onChange={() => {}} />
                </SettingItem>
              </div>
            </div>

            <div>
              <h3 className="text-lg font-bold text-eclipse-text mb-4">Change Password</h3>
              <div className="bg-eclipse-card border border-eclipse-border rounded-xl p-6">
                <div className="space-y-4">
                  <div>
                    <label className="block text-sm font-medium text-eclipse-text mb-2">
                      Current Password
                    </label>
                    <input
                      type="password"
                      className="w-full px-4 py-3 bg-eclipse-dark border border-eclipse-border rounded-lg text-eclipse-text focus:outline-none focus:border-eclipse-accent"
                    />
                  </div>
                  <div>
                    <label className="block text-sm font-medium text-eclipse-text mb-2">
                      New Password
                    </label>
                    <input
                      type="password"
                      className="w-full px-4 py-3 bg-eclipse-dark border border-eclipse-border rounded-lg text-eclipse-text focus:outline-none focus:border-eclipse-accent"
                    />
                  </div>
                  <div>
                    <label className="block text-sm font-medium text-eclipse-text mb-2">
                      Confirm New Password
                    </label>
                    <input
                      type="password"
                      className="w-full px-4 py-3 bg-eclipse-dark border border-eclipse-border rounded-lg text-eclipse-text focus:outline-none focus:border-eclipse-accent"
                    />
                  </div>
                  <button className="px-6 py-3 bg-eclipse-accent hover:bg-eclipse-accent-hover rounded-lg transition-all text-white font-medium">
                    Update Password
                  </button>
                </div>
              </div>
            </div>
          </div>
        )

      case 'appearance':
        return (
          <div>
            <h3 className="text-lg font-bold text-eclipse-text mb-4">Appearance Settings</h3>
            <div className="bg-eclipse-card border border-eclipse-border rounded-xl p-6 space-y-4">
              <SettingItem label="Theme" description="Choose your preferred theme">
                <select className="px-4 py-2 bg-eclipse-dark border border-eclipse-border rounded-lg text-eclipse-text focus:outline-none focus:border-eclipse-accent">
                  <option>Dark</option>
                  <option>Light</option>
                  <option>Auto</option>
                </select>
              </SettingItem>
              <SettingItem label="Accent Color" description="Customize the accent color">
                <div className="flex space-x-2">
                  <button className="w-8 h-8 rounded-full bg-eclipse-accent border-2 border-white"></button>
                  <button className="w-8 h-8 rounded-full bg-purple-600"></button>
                  <button className="w-8 h-8 rounded-full bg-blue-600"></button>
                  <button className="w-8 h-8 rounded-full bg-green-600"></button>
                </div>
              </SettingItem>
              <SettingItem
                label="Compact mode"
                description="Reduce spacing and padding for a more compact UI"
              >
                <Toggle enabled={false} onChange={() => {}} />
              </SettingItem>
              <SettingItem
                label="Show animations"
                description="Enable UI animations and transitions"
              >
                <Toggle enabled={true} onChange={() => {}} />
              </SettingItem>
            </div>
          </div>
        )

      case 'advanced':
        return (
          <div>
            <h3 className="text-lg font-bold text-eclipse-text mb-4">Advanced Settings</h3>
            <div className="bg-eclipse-card border border-eclipse-border rounded-xl p-6 space-y-4">
              <SettingItem
                label="Debug mode"
                description="Enable detailed logging and debug information"
              >
                <Toggle enabled={false} onChange={() => {}} />
              </SettingItem>
              <SettingItem
                label="Hardware acceleration"
                description="Use GPU acceleration for better performance"
              >
                <Toggle enabled={true} onChange={() => {}} />
              </SettingItem>
              <SettingItem
                label="Auto-update"
                description="Automatically download and install updates"
              >
                <Toggle enabled={true} onChange={() => {}} />
              </SettingItem>
              <SettingItem label="Log level" description="Set the logging verbosity">
                <select className="px-4 py-2 bg-eclipse-dark border border-eclipse-border rounded-lg text-eclipse-text focus:outline-none focus:border-eclipse-accent">
                  <option>Error</option>
                  <option>Warn</option>
                  <option>Info</option>
                  <option>Debug</option>
                </select>
              </SettingItem>
            </div>

            <div className="mt-6">
              <h3 className="text-lg font-bold text-eclipse-text mb-4">Data Management</h3>
              <div className="bg-eclipse-card border border-eclipse-border rounded-xl p-6">
                <div className="space-y-3">
                  <button className="w-full px-6 py-3 bg-eclipse-dark hover:bg-eclipse-border border border-eclipse-border rounded-lg transition-all text-eclipse-text font-medium text-left">
                    Export All Data
                  </button>
                  <button className="w-full px-6 py-3 bg-eclipse-dark hover:bg-eclipse-border border border-eclipse-border rounded-lg transition-all text-eclipse-text font-medium text-left">
                    Import Data
                  </button>
                  <button className="w-full px-6 py-3 bg-eclipse-error hover:bg-eclipse-error/90 rounded-lg transition-all text-white font-medium text-left">
                    Clear All Data
                  </button>
                </div>
              </div>
            </div>
          </div>
        )

      default:
        return null
    }
  }

  return (
    <div className="space-y-6">
      {/* Header */}
      <div className="flex items-center justify-between">
        <div>
          <h2 className="text-2xl font-bold text-eclipse-text">Settings</h2>
          <p className="text-sm text-eclipse-text-dim mt-1">Manage your application preferences</p>
        </div>
        <button className="flex items-center space-x-2 px-6 py-2 bg-eclipse-accent hover:bg-eclipse-accent-hover rounded-lg transition-all shadow-lg shadow-eclipse-accent/20">
          <Save className="w-5 h-5" />
          <span className="font-medium">Save Changes</span>
        </button>
      </div>

      {/* Content */}
      <div className="grid grid-cols-1 lg:grid-cols-4 gap-6">
        {/* Sidebar */}
        <div className="bg-eclipse-card border border-eclipse-border rounded-xl p-4">
          <nav className="space-y-1">
            {tabs.map((tab) => {
              const Icon = tab.icon
              const isActive = activeTab === tab.id
              return (
                <button
                  key={tab.id}
                  onClick={() => setActiveTab(tab.id)}
                  className={`w-full flex items-center space-x-3 px-4 py-3 rounded-lg transition-all ${
                    isActive
                      ? 'bg-eclipse-accent text-white'
                      : 'text-eclipse-text-dim hover:bg-eclipse-dark hover:text-eclipse-text'
                  }`}
                >
                  <Icon className="w-5 h-5" />
                  <span className="font-medium">{tab.name}</span>
                </button>
              )
            })}
          </nav>
        </div>

        {/* Main Content */}
        <div className="lg:col-span-3">{renderContent()}</div>
      </div>
    </div>
  )
}

export default SettingsPage
