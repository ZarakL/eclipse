import React, { useState } from 'react'
import { Plus, Upload, Download, Trash2, ChevronRight, ChevronDown } from 'lucide-react'

function Proxies() {
  const [expandedGroups, setExpandedGroups] = useState(['residential', 'isp'])
  const [selectedGroup, setSelectedGroup] = useState('resi-group-1')

  const proxyTree = [
    {
      id: 'residential',
      name: 'Residential',
      type: 'parent',
      children: [
        { id: 'resi-group-1', name: 'US East', count: 50 },
        { id: 'resi-group-2', name: 'US West', count: 35 },
        { id: 'resi-group-3', name: 'Europe', count: 28 },
        { id: 'resi-group-4', name: 'Asia Pacific', count: 42 },
      ]
    },
    {
      id: 'isp',
      name: 'ISP',
      type: 'parent',
      children: [
        { id: 'isp-group-1', name: 'Premium ISP', count: 20 },
        { id: 'isp-group-2', name: 'Standard ISP', count: 15 },
      ]
    },
  ]

  const allProxies = {
    'resi-group-1': [
      { id: 1, host: '192.168.1.100:8080', username: 'user1', password: 'pass1' },
      { id: 2, host: '192.168.1.101:8080', username: 'user2', password: 'pass2' },
      { id: 3, host: '192.168.1.102:8080', username: 'user3', password: 'pass3' },
    ],
    'resi-group-2': [
      { id: 4, host: '192.168.2.100:8080', username: 'user4', password: 'pass4' },
    ],
    'resi-group-3': [],
    'resi-group-4': [],
    'isp-group-1': [],
    'isp-group-2': [],
  }

  const proxies = allProxies[selectedGroup] || []

  const toggleGroup = (groupId) => {
    setExpandedGroups(prev =>
      prev.includes(groupId)
        ? prev.filter(id => id !== groupId)
        : [...prev, groupId]
    )
  }

  const getSelectedGroupName = () => {
    for (const parent of proxyTree) {
      const child = parent.children?.find(c => c.id === selectedGroup)
      if (child) return child.name
    }
    return ''
  }

  return (
    <div className="h-full flex gap-0">
      {/* Left Sidebar - Tree */}
      <div className="w-72 bg-eclipse-bg-elevated border-r border-eclipse-border flex flex-col">
        <div className="px-5 py-4 border-b border-eclipse-border flex items-center justify-between">
          <span className="text-sm font-semibold text-eclipse-text">Proxy Groups</span>
          <button className="w-8 h-8 flex items-center justify-center rounded-lg bg-eclipse-purple hover:bg-eclipse-purple-dark shadow-sm transition-all duration-200">
            <Plus className="w-4 h-4 text-white" strokeWidth={2} />
          </button>
        </div>

        <div className="flex-1 overflow-y-auto">
          {proxyTree.map((parent) => (
            <div key={parent.id}>
              {/* Parent Group */}
              <button
                onClick={() => toggleGroup(parent.id)}
                className="w-full px-5 py-3 text-left border-b border-eclipse-border hover:bg-eclipse-bg-card transition-all flex items-center justify-between"
              >
                <div className="flex items-center space-x-2">
                  {expandedGroups.includes(parent.id) ? (
                    <ChevronDown className="w-4 h-4 text-eclipse-text-secondary" strokeWidth={2} />
                  ) : (
                    <ChevronRight className="w-4 h-4 text-eclipse-text-secondary" strokeWidth={2} />
                  )}
                  <span className="text-sm font-semibold text-eclipse-text">{parent.name}</span>
                </div>
              </button>

              {/* Children Groups */}
              {expandedGroups.includes(parent.id) && parent.children?.map((child) => (
                <button
                  key={child.id}
                  onClick={() => setSelectedGroup(child.id)}
                  className={`w-full px-5 py-3 pl-10 text-left border-b border-eclipse-border transition-all ${
                    selectedGroup === child.id
                      ? 'bg-eclipse-purple/10'
                      : 'hover:bg-eclipse-bg-card'
                  }`}
                >
                  <div className="flex items-center justify-between mb-1">
                    <span className="text-sm font-medium text-eclipse-text">{child.name}</span>
                  </div>
                  <div className="text-xs text-eclipse-text-secondary">
                    {child.count} Proxies
                  </div>
                </button>
              ))}
            </div>
          ))}
        </div>
      </div>

      {/* Main Area */}
      <div className="flex-1 bg-eclipse-bg flex flex-col">
        {/* Header */}
        <div className="px-6 py-4 border-b border-eclipse-border flex items-center justify-between">
          <div>
            <h2 className="text-lg font-semibold text-eclipse-text">{getSelectedGroupName()}</h2>
            <p className="text-sm text-eclipse-text-secondary mt-0.5">
              {proxies.length} Proxies
            </p>
          </div>
          <div className="flex items-center space-x-2">
            <button className="flex items-center gap-2 px-4 py-2 bg-eclipse-purple hover:bg-eclipse-purple-dark text-white rounded-lg shadow-sm hover:-translate-y-0.5 transition-all duration-200">
              <Plus className="w-4 h-4" strokeWidth={2} />
              <span>Add Proxy</span>
            </button>
            <button className="flex items-center gap-2 px-4 py-2 border border-eclipse-border text-eclipse-text-secondary rounded-lg hover:bg-eclipse-bg-card hover:border-eclipse-purple/20 shadow-sm transition-all duration-200">
              <Upload className="w-4 h-4" strokeWidth={2} />
              <span>Import</span>
            </button>
            <button className="flex items-center gap-2 px-4 py-2 border border-eclipse-border text-eclipse-text-secondary rounded-lg hover:bg-eclipse-bg-card hover:border-eclipse-purple/20 shadow-sm transition-all duration-200">
              <Download className="w-4 h-4" strokeWidth={2} />
              <span>Export</span>
            </button>
            <button className="px-4 py-2 border border-eclipse-error text-eclipse-error rounded-lg hover:bg-eclipse-error/10 shadow-sm transition-all duration-200">
              Clear
            </button>
          </div>
        </div>

        {/* Search Bar */}
        <div className="px-6 py-3 border-b border-eclipse-border">
          <input
            type="text"
            placeholder="Search for proxies..."
            className="w-full px-4 py-2 bg-eclipse-bg-card border border-eclipse-border rounded-lg text-sm text-eclipse-text placeholder-eclipse-text-dim focus:outline-none focus:border-eclipse-purple transition-colors"
          />
        </div>

        {/* Table */}
        <div className="flex-1 overflow-auto">
          <table className="w-full">
            <thead className="bg-eclipse-bg-elevated sticky top-0">
              <tr>
                <th className="px-6 py-3 text-left">
                  <input type="checkbox" className="rounded" />
                </th>
                <th className="px-6 py-3 text-left text-xs font-medium text-eclipse-text-secondary uppercase">Host:Port</th>
                <th className="px-6 py-3 text-left text-xs font-medium text-eclipse-text-secondary uppercase">Username</th>
                <th className="px-6 py-3 text-left text-xs font-medium text-eclipse-text-secondary uppercase">Password</th>
                <th className="px-6 py-3 text-left text-xs font-medium text-eclipse-text-secondary uppercase">Actions</th>
              </tr>
            </thead>
            <tbody>
              {proxies.map((proxy) => (
                <tr key={proxy.id} className="border-t border-eclipse-border hover:bg-eclipse-bg-card transition-all duration-200">
                  <td className="px-6 py-4">
                    <input type="checkbox" className="rounded" />
                  </td>
                  <td className="px-6 py-4 text-sm font-medium text-eclipse-text font-mono">{proxy.host}</td>
                  <td className="px-6 py-4 text-sm text-eclipse-text-secondary">{proxy.username}</td>
                  <td className="px-6 py-4 text-sm text-eclipse-text-secondary font-mono">••••••</td>
                  <td className="px-6 py-4">
                    <button className="text-eclipse-error hover:text-eclipse-error/80 transition-colors" title="Delete proxy">
                      <Trash2 className="w-4 h-4" strokeWidth={2} />
                    </button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </div>
    </div>
  )
}

export default Proxies
