import React, { useState, useEffect } from 'react';
import { Plus, Trash2, Zap, Loader2, X, AlertCircle } from 'lucide-react';
import ConfirmDialog from '../components/ConfirmDialog';
import {
  GetAllProxyGroups,
  CreateProxyGroup,
  DeleteProxyGroup,
  GetProxiesInGroup,
  AddProxyToGroup,
  RemoveProxyFromGroup,
  BulkAddProxiesToGroup,
  TestProxy,
} from '../../wailsjs/go/main/App';
import { EventsOn, EventsOff } from '../../wailsjs/runtime/runtime';

function ProxyGroups() {
  const [groups, setGroups] = useState([]);
  const [selectedGroup, setSelectedGroup] = useState(null);
  const [groupProxies, setGroupProxies] = useState([]);
  const [newGroupName, setNewGroupName] = useState('');
  const [newProxy, setNewProxy] = useState('');
  const [showCreateDialog, setShowCreateDialog] = useState(false);
  const [showBulkImportModal, setShowBulkImportModal] = useState(false);
  const [bulkImportText, setBulkImportText] = useState('');
  const [bulkValidation, setBulkValidation] = useState({ valid: 0, invalid: 0, duplicates: 0 });
  const [testUrl, setTestUrl] = useState('https://www.google.com');
  const [testResults, setTestResults] = useState({});
  const [testingAll, setTestingAll] = useState(false);
  const [dialog, setDialog] = useState(null);

  useEffect(() => {
    loadGroups();
    // Backend emits this any time a proxy group mutates (create, delete, bulk add,
    // remove). Keep sidebar counts in sync instead of requiring a remount.
    EventsOn('proxy_groups:updated', () => loadGroups());
    return () => EventsOff('proxy_groups:updated');
  }, []);

  useEffect(() => {
    if (selectedGroup) {
      loadGroupProxies(selectedGroup.id);
    }
  }, [selectedGroup]);

  const loadGroups = async () => {
    try {
      const data = await GetAllProxyGroups();
      setGroups(data || []);
    } catch (err) {
      console.error('Failed to load proxy groups:', err);
    }
  };

  const loadGroupProxies = async (groupId) => {
    try {
      const proxies = await GetProxiesInGroup(groupId);
      setGroupProxies(proxies || []);
    } catch (err) {
      console.error('Failed to load proxies:', err);
      setGroupProxies([]);
    }
  };

  const handleCreateGroup = async () => {
    if (!newGroupName.trim()) {
      setDialog({ title: 'Missing Name', message: 'Please enter a group name.', confirmText: 'OK', onConfirm: () => setDialog(null) });
      return;
    }

    try {
      await CreateProxyGroup(newGroupName);
      setNewGroupName('');
      setShowCreateDialog(false);
      loadGroups();
    } catch (err) {
      setDialog({ title: 'Error', message: `Failed to create group: ${err}`, confirmText: 'OK', onConfirm: () => setDialog(null) });
    }
  };

  const handleDeleteGroup = async (groupId) => {
    setDialog({
      title: 'Delete Group',
      message: 'Delete this proxy group? All proxies in this group will be removed.',
      confirmText: 'Delete',
      variant: 'destructive',
      onConfirm: async () => {
        setDialog(null);
        try {
          await DeleteProxyGroup(groupId);
          if (selectedGroup?.id === groupId) {
            setSelectedGroup(null);
            setGroupProxies([]);
          }
          loadGroups();
        } catch (err) {
          setDialog({ title: 'Error', message: `Failed to delete group: ${err}`, confirmText: 'OK', onConfirm: () => setDialog(null) });
        }
      }
    });
  };

  const handleAddProxy = async () => {
    if (!selectedGroup) {
      setDialog({ title: 'No Group Selected', message: 'Please select a group first.', confirmText: 'OK', onConfirm: () => setDialog(null) });
      return;
    }

    if (!newProxy.trim()) {
      setDialog({ title: 'Missing Proxy', message: 'Please enter a proxy.', confirmText: 'OK', onConfirm: () => setDialog(null) });
      return;
    }

    // Validate format: host:port:username:password
    const parts = newProxy.split(':');
    if (parts.length !== 4) {
      setDialog({ title: 'Invalid Format', message: 'Invalid proxy format. Expected: host:port:username:password', confirmText: 'OK', onConfirm: () => setDialog(null) });
      return;
    }

    try {
      await AddProxyToGroup(selectedGroup.id, newProxy);
      setNewProxy('');
      loadGroupProxies(selectedGroup.id);
    } catch (err) {
      setDialog({ title: 'Error', message: `Failed to add proxy: ${err}`, confirmText: 'OK', onConfirm: () => setDialog(null) });
    }
  };

  const handleRemoveProxy = async (proxy) => {
    setDialog({
      title: 'Remove Proxy',
      message: `Remove proxy ${proxy.host}:${proxy.port}?`,
      confirmText: 'Remove',
      variant: 'destructive',
      onConfirm: async () => {
        setDialog(null);
        try {
          await RemoveProxyFromGroup(selectedGroup.id, proxy.host, proxy.port);
          loadGroupProxies(selectedGroup.id);
        } catch (err) {
          setDialog({ title: 'Error', message: `Failed to remove proxy: ${err}`, confirmText: 'OK', onConfirm: () => setDialog(null) });
        }
      }
    });
  };

  const handleTestProxy = async (proxy) => {
    const key = `${proxy.host}:${proxy.port}`;
    setTestResults(prev => ({ ...prev, [key]: { testing: true } }));
    try {
      const result = await TestProxy(proxy.host, proxy.port, proxy.username, proxy.password, testUrl);
      setTestResults(prev => ({ ...prev, [key]: { testing: false, ...result } }));
    } catch (err) {
      setTestResults(prev => ({ ...prev, [key]: { testing: false, success: false, error: String(err) } }));
    }
  };

  const handleTestAll = async () => {
    setTestingAll(true);
    const promises = groupProxies.map(proxy => handleTestProxy(proxy));
    await Promise.all(promises);
    setTestingAll(false);
  };

  const validateProxies = (text) => {
    if (!text.trim()) {
      return { valid: 0, invalid: 0, duplicates: 0, validProxies: [], invalidLines: [] };
    }

    const lines = text.split('\n').map(line => line.trim()).filter(line => line);
    const validProxies = [];
    const invalidLines = [];
    const seen = new Set();
    let duplicates = 0;

    lines.forEach((line, index) => {
      const parts = line.split(':');

      if (parts.length !== 4 && parts.length !== 2) {
        invalidLines.push({ line: index + 1, text: line, reason: 'Invalid format' });
        return;
      }

      const port = parseInt(parts[1], 10);
      if (isNaN(port) || port < 1 || port > 65535) {
        invalidLines.push({ line: index + 1, text: line, reason: 'Invalid port' });
        return;
      }

      const key = line;
      if (seen.has(key)) {
        duplicates++;
        return;
      }
      seen.add(key);

      validProxies.push(line);
    });

    return { valid: validProxies.length, invalid: invalidLines.length, duplicates, validProxies, invalidLines };
  };

  const handleBulkImportTextChange = (e) => {
    const text = e.target.value;
    setBulkImportText(text);
    setBulkValidation(validateProxies(text));
  };

  const handleBulkImport = async () => {
    const validation = validateProxies(bulkImportText);

    if (validation.valid === 0) {
      setDialog({ title: 'No Valid Proxies', message: 'No valid proxies found.', confirmText: 'OK', onConfirm: () => setDialog(null) });
      return;
    }

    if (validation.invalid > 0) {
      setDialog({
        title: 'Invalid Proxies Found',
        message: `Found ${validation.invalid} invalid proxies. Continue importing ${validation.valid} valid proxies?`,
        confirmText: 'Continue',
        variant: 'default',
        onConfirm: async () => {
          setDialog(null);
          await doBulkImport(validation);
        }
      });
      return;
    }

    await doBulkImport(validation);
  };

  const doBulkImport = async (validation) => {
    try {
      await BulkAddProxiesToGroup(selectedGroup.id, validation.validProxies);
      setDialog({ title: 'Import Complete', message: `Successfully imported ${validation.valid} proxies.`, confirmText: 'OK', onConfirm: () => setDialog(null) });
      setShowBulkImportModal(false);
      setBulkImportText('');
      setBulkValidation({ valid: 0, invalid: 0, duplicates: 0 });
      loadGroupProxies(selectedGroup.id);
      // Also refresh the left sidebar so its per-group count reflects the import.
      // Without this, the sidebar shows the pre-import count until the page is remounted.
      loadGroups();
    } catch (err) {
      setDialog({ title: 'Import Failed', message: `Failed to import proxies: ${err}`, confirmText: 'OK', onConfirm: () => setDialog(null) });
    }
  };

  return (
    <div className="h-full flex flex-col bg-eclipse-bg">
      <div className="flex-1 flex gap-4 p-4 min-h-0">
        {/* Left Sidebar - Groups */}
        <div className="w-48 shrink-0">
          <div className="bg-eclipse-bg-elevated border border-eclipse-border rounded-xl flex flex-col h-full overflow-hidden">
            <div className="px-3 py-2.5 border-b border-eclipse-border flex items-center justify-between">
              <span className="font-mono text-[0.625rem] text-eclipse-text-dim tracking-wider uppercase">Groups</span>
              <button
                onClick={() => setShowCreateDialog(true)}
                className="w-5 h-5 flex items-center justify-center rounded bg-eclipse-purple hover:bg-eclipse-purple-dark transition-colors"
              >
                <Plus size={12} strokeWidth={2} className="text-white" />
              </button>
            </div>

            {groups.length === 0 ? (
              <div className="flex-1 flex items-center justify-center px-3">
                <p className="text-xs text-eclipse-text-dim text-center">No groups yet</p>
              </div>
            ) : (
              <div className="flex-1 overflow-auto">
                {groups.map((group) => (
                  <div
                    key={group.id}
                    className={`group relative px-3 py-2 cursor-pointer transition-colors ${
                      selectedGroup?.id === group.id
                        ? 'bg-eclipse-purple/10'
                        : 'hover:bg-eclipse-bg-card'
                    }`}
                    onClick={() => setSelectedGroup(group)}
                  >
                    <div className="flex items-center justify-between min-w-0">
                      <span className="text-xs font-medium text-eclipse-text truncate">{group.name}</span>
                      <span className="text-[0.625rem] text-eclipse-text-dim group-hover:opacity-0 transition-opacity">
                        {group.proxies?.length || 0}
                      </span>
                      <button
                        onClick={(e) => {
                          e.stopPropagation();
                          handleDeleteGroup(group.id);
                        }}
                        className="absolute right-2 top-1/2 -translate-y-1/2 opacity-0 group-hover:opacity-100 p-0.5 text-eclipse-text-dim hover:text-red-400 transition-all"
                        title="Delete group"
                      >
                        <Trash2 size={12} strokeWidth={2} />
                      </button>
                    </div>
                  </div>
                ))}
              </div>
            )}
          </div>
        </div>

        {/* Right Panel - Proxies */}
        <div className="flex-1 min-w-0 overflow-auto">
          <div className="bg-eclipse-bg-elevated border border-eclipse-border rounded-xl overflow-hidden flex flex-col h-full">
            {selectedGroup ? (
              <>
                {/* Internal Header */}
                <div className="px-4 py-2.5 border-b border-eclipse-border flex items-center justify-between">
                  <span className="text-xs text-eclipse-text-dim">{groupProxies.length} {groupProxies.length === 1 ? 'proxy' : 'proxies'}</span>
                  <button
                    onClick={() => setShowBulkImportModal(true)}
                    className="px-2.5 py-1 text-xs bg-eclipse-purple hover:bg-eclipse-purple-dark text-white rounded-lg transition-colors"
                  >
                    Import Proxies
                  </button>
                </div>

                {/* Test URL Bar */}
                <div className="px-4 py-2 border-b border-eclipse-border flex items-center gap-2">
                  <input
                    type="text"
                    value={testUrl}
                    onChange={(e) => setTestUrl(e.target.value)}
                    placeholder="Test URL"
                    className="flex-1 bg-eclipse-bg border border-eclipse-border rounded-lg px-3 py-1 text-xs text-eclipse-text font-mono focus:border-eclipse-purple/40 focus:outline-none transition-colors"
                  />
                  <button
                    onClick={handleTestAll}
                    disabled={testingAll || groupProxies.length === 0}
                    className="px-2.5 py-1 text-xs text-eclipse-text-secondary hover:text-eclipse-text hover:bg-eclipse-bg-card rounded-lg border border-eclipse-border transition-all disabled:opacity-40 disabled:cursor-not-allowed"
                  >
                    {testingAll ? (
                      <Loader2 size={12} className="animate-spin inline mr-1" strokeWidth={2} />
                    ) : (
                      <Zap size={12} className="inline mr-1" strokeWidth={2} />
                    )}
                    Test All
                  </button>
                </div>

                {/* Proxy List */}
                {groupProxies.length === 0 ? (
                  <div className="flex-1 flex items-center justify-center">
                    <p className="text-eclipse-text-dim text-sm">No proxies in this group</p>
                  </div>
                ) : (
                  <div className="flex-1 overflow-auto min-h-0">
                    <table className="w-full">
                      <thead className="bg-eclipse-bg-elevated sticky top-0">
                        <tr>
                          <th className="px-4 py-2 text-left text-[0.6875rem] font-medium text-eclipse-text-dim uppercase tracking-wider">Proxy</th>
                          <th className="px-4 py-2 text-left text-[0.6875rem] font-medium text-eclipse-text-dim uppercase tracking-wider">Auth</th>
                          <th className="px-4 py-2 text-left text-[0.6875rem] font-medium text-eclipse-text-dim uppercase tracking-wider">Latency</th>
                          <th className="px-4 py-2 text-right text-[0.6875rem] font-medium text-eclipse-text-dim uppercase tracking-wider">Actions</th>
                        </tr>
                      </thead>
                      <tbody>
                        {groupProxies.map((proxy, index) => {
                          const key = `${proxy.host}:${proxy.port}`;
                          const result = testResults[key];
                          const hasAuth = !!proxy.username;

                          return (
                            <tr key={index} className="border-t border-eclipse-border group hover:bg-eclipse-bg-card transition-colors">
                              <td className="px-4 py-2.5">
                                <span className="font-mono text-[0.8125rem] text-eclipse-text">
                                  {proxy.host}:{proxy.port}
                                  {hasAuth && (
                                    <span className="text-eclipse-text-secondary">
                                      :{proxy.username}:{'••••'}
                                    </span>
                                  )}
                                </span>
                              </td>
                              <td className="px-4 py-2.5">
                                <span className="text-xs text-eclipse-text-secondary">{hasAuth ? 'Yes' : 'No'}</span>
                              </td>
                              <td className="px-4 py-2.5">
                                <span className="font-mono text-xs">
                                  {result?.testing ? (
                                    <Loader2 size={13} className="animate-spin text-eclipse-text-secondary" />
                                  ) : result?.success ? (
                                    <span className="text-eclipse-success font-semibold">{result.latency_ms}ms</span>
                                  ) : result?.error ? (
                                    <span className="text-eclipse-error" title={result.error}>fail</span>
                                  ) : (
                                    <span className="text-eclipse-text-secondary">--</span>
                                  )}
                                </span>
                              </td>
                              <td className="px-4 py-2.5 text-right">
                                <div className="inline-flex items-center gap-1">
                                  <button
                                    onClick={() => handleTestProxy(proxy)}
                                    disabled={result?.testing}
                                    className="p-1 text-eclipse-text-dim hover:text-eclipse-text transition-colors disabled:opacity-40"
                                    title="Test proxy"
                                  >
                                    {result?.testing ? (
                                      <Loader2 size={13} className="animate-spin" strokeWidth={2} />
                                    ) : (
                                      <Zap size={13} strokeWidth={2} />
                                    )}
                                  </button>
                                  <button
                                    onClick={() => handleRemoveProxy(proxy)}
                                    className="p-1 text-eclipse-text-dim hover:text-red-400 transition-colors"
                                    title="Remove proxy"
                                  >
                                    <Trash2 size={13} strokeWidth={2} />
                                  </button>
                                </div>
                              </td>
                            </tr>
                          );
                        })}
                      </tbody>
                    </table>
                  </div>
                )}
              </>
            ) : (
              <div className="flex-1 flex items-center justify-center">
                <p className="text-eclipse-text-dim text-sm">Select a proxy group</p>
              </div>
            )}
          </div>
        </div>
      </div>

      {/* Create Group Dialog */}
      {showCreateDialog && (
        <div className="fixed inset-0 bg-black/60 flex items-center justify-center z-50">
          <div className="bg-eclipse-bg-elevated rounded-2xl max-w-sm w-full border border-eclipse-border shadow-lg flex flex-col">
            <div className="px-5 py-3 border-b border-eclipse-border">
              <h3 className="text-sm font-semibold text-eclipse-text">Create Proxy Group</h3>
            </div>
            <div className="px-5 py-4">
              <input
                type="text"
                value={newGroupName}
                onChange={(e) => setNewGroupName(e.target.value)}
                onKeyPress={(e) => e.key === 'Enter' && handleCreateGroup()}
                placeholder="Group name (e.g., Residential US)"
                className="w-full bg-eclipse-bg border border-eclipse-border rounded-lg px-3 py-1.5 text-[0.8125rem] text-eclipse-text focus:border-eclipse-purple/40 focus:outline-none transition-colors"
                autoFocus
              />
            </div>
            <div className="px-5 py-3 border-t border-eclipse-border flex gap-2 justify-end">
              <button
                onClick={() => {
                  setShowCreateDialog(false);
                  setNewGroupName('');
                }}
                className="px-3 py-1.5 text-xs text-eclipse-text-secondary hover:text-eclipse-text bg-eclipse-bg-card border border-eclipse-border rounded-lg transition-colors"
              >
                Cancel
              </button>
              <button
                onClick={handleCreateGroup}
                className="px-3 py-1.5 text-xs bg-eclipse-purple hover:bg-eclipse-purple-dark text-white rounded-lg transition-colors"
              >
                Create
              </button>
            </div>
          </div>
        </div>
      )}

      {/* Bulk Import Modal */}
      {showBulkImportModal && (
        <div className="fixed inset-0 bg-black/60 flex items-center justify-center z-50 p-4">
          <div className="bg-eclipse-bg-elevated rounded-2xl max-w-xl w-full border border-eclipse-border shadow-lg flex flex-col max-h-[85vh]">
            {/* Fixed Header */}
            <div className="px-5 py-3 border-b border-eclipse-border flex items-center justify-between">
              <div>
                <h3 className="text-sm font-semibold text-eclipse-text">Import Proxies</h3>
                <p className="text-xs text-eclipse-text-secondary mt-0.5">Import to {selectedGroup?.name}</p>
              </div>
              <button
                onClick={() => {
                  setShowBulkImportModal(false);
                  setBulkImportText('');
                  setBulkValidation({ valid: 0, invalid: 0, duplicates: 0 });
                }}
                className="p-1 rounded-lg hover:bg-eclipse-bg-card flex items-center justify-center transition-colors"
              >
                <X size={16} className="text-eclipse-text-secondary" strokeWidth={2} />
              </button>
            </div>

            {/* Scrollable Body */}
            <div className="overflow-y-auto px-5 py-4 space-y-4">
              {/* Validation Stats */}
              <div className="grid grid-cols-3 gap-3">
                <div className="bg-eclipse-success/10 border border-eclipse-success/20 rounded-lg p-3">
                  <p className="text-[0.625rem] text-eclipse-text-secondary uppercase tracking-wide mb-0.5">Valid</p>
                  <p className="text-lg font-bold text-eclipse-success">{bulkValidation.valid}</p>
                </div>
                <div className="bg-eclipse-error/10 border border-eclipse-error/20 rounded-lg p-3">
                  <p className="text-[0.625rem] text-eclipse-text-secondary uppercase tracking-wide mb-0.5">Invalid</p>
                  <p className="text-lg font-bold text-eclipse-error">{bulkValidation.invalid}</p>
                </div>
                <div className="bg-eclipse-warning/10 border border-eclipse-warning/20 rounded-lg p-3">
                  <p className="text-[0.625rem] text-eclipse-text-secondary uppercase tracking-wide mb-0.5">Duplicates</p>
                  <p className="text-lg font-bold text-eclipse-warning">{bulkValidation.duplicates}</p>
                </div>
              </div>

              {/* Textarea */}
              <div>
                <label className="text-xs font-semibold text-eclipse-text-secondary uppercase tracking-wide mb-2 block">
                  Proxy List (one per line)
                </label>
                <textarea
                  value={bulkImportText}
                  onChange={handleBulkImportTextChange}
                  placeholder={"Enter one or more proxies (one per line)\n\nFormat:\nhost:port:username:password\nor\nhost:port\n\nExample:\n192.168.1.1:8080:user:pass\n10.0.0.1:3128"}
                  rows={8}
                  className="w-full bg-eclipse-bg border border-eclipse-border rounded-lg px-3 py-2 text-[0.8125rem] text-eclipse-text font-mono focus:border-eclipse-purple/40 focus:outline-none transition-colors resize-none"
                  autoFocus
                />
                <p className="text-xs text-eclipse-text-secondary mt-1.5">
                  Supports single or multiple proxies. Formats: host:port:username:password or host:port
                </p>
              </div>

              {/* Invalid Lines */}
              {bulkValidation.invalid > 0 && (
                <div className="bg-eclipse-error/10 border border-eclipse-error/30 rounded-lg p-4">
                  <div className="flex items-start gap-2 mb-2">
                    <AlertCircle className="w-4 h-4 text-eclipse-error mt-0.5 flex-shrink-0" strokeWidth={2} />
                    <div className="flex-1">
                      <p className="text-sm font-semibold text-eclipse-error mb-1">Invalid Proxies Found</p>
                      <p className="text-xs text-eclipse-text-secondary mb-2">
                        The following lines have errors (showing first 5):
                      </p>
                      <div className="space-y-1 max-h-32 overflow-y-auto">
                        {validateProxies(bulkImportText).invalidLines.slice(0, 5).map((err, idx) => (
                          <div key={idx} className="text-xs font-mono bg-eclipse-bg-card rounded px-2 py-1">
                            <span className="text-eclipse-error font-bold">Line {err.line}:</span>{' '}
                            <span className="text-eclipse-text-secondary">{err.text}</span>{' '}
                            <span className="text-eclipse-warning">({err.reason})</span>
                          </div>
                        ))}
                      </div>
                    </div>
                  </div>
                </div>
              )}
            </div>

            {/* Fixed Footer */}
            <div className="px-5 py-3 border-t border-eclipse-border flex gap-2 justify-end">
              <button
                onClick={() => {
                  setShowBulkImportModal(false);
                  setBulkImportText('');
                  setBulkValidation({ valid: 0, invalid: 0, duplicates: 0 });
                }}
                className="px-3 py-1.5 text-xs text-eclipse-text-secondary hover:text-eclipse-text bg-eclipse-bg-card border border-eclipse-border rounded-lg transition-colors"
              >
                Cancel
              </button>
              <button
                onClick={handleBulkImport}
                disabled={bulkValidation.valid === 0}
                className="px-3 py-1.5 text-xs bg-eclipse-purple hover:bg-eclipse-purple-dark text-white rounded-lg transition-colors disabled:opacity-50 disabled:cursor-not-allowed"
              >
                Import {bulkValidation.valid > 0 ? `${bulkValidation.valid} ` : ''}Proxies
              </button>
            </div>
          </div>
        </div>
      )}

      {/* Confirm Dialog */}
      {dialog && (
        <ConfirmDialog
          title={dialog.title}
          message={dialog.message}
          confirmText={dialog.confirmText}
          variant={dialog.variant}
          onConfirm={dialog.onConfirm}
          onCancel={() => setDialog(null)}
        />
      )}
    </div>
  );
}

export default ProxyGroups;
