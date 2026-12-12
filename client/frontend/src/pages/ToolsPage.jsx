import React, { useState, useEffect, useRef } from 'react';
import { Send, ExternalLink, FlaskConical, Play, Square } from 'lucide-react';
import { ForcePingSKU, StartATCSimulation, StopATCSimulation, GetATCSimStatus } from '../../wailsjs/go/main/App';

const PRESETS = [
  { label: 'Live Drop', dcoPhase1: 3, shapeBlocks: 1, dcoPhase2: 3 },
  { label: 'DCO Only',  dcoPhase1: 5, shapeBlocks: 0, dcoPhase2: 0 },
  { label: 'Shape Only',dcoPhase1: 0, shapeBlocks: 1, dcoPhase2: 0 },
  { label: 'Custom',    dcoPhase1: 0, shapeBlocks: 0, dcoPhase2: 0 },
];

function ToolsPage({ forcePingDetached = false, onDetachForcePing }) {
  const [skuInput, setSkuInput] = useState('');
  const [isLoading, setIsLoading] = useState(false);

  // Simulation state
  const [preset, setPreset] = useState('Live Drop');
  const [dcoPhase1, setDcoPhase1] = useState(3);
  const [shapeBlocks, setShapeBlocks] = useState(1);
  const [dcoPhase2, setDcoPhase2] = useState(3);
  const [simEnabled, setSimEnabled] = useState(false);
  const [simStatus, setSimStatus] = useState({ enabled: false, total_injected: 0 });
  const [isStarting, setIsStarting] = useState(false);
  const pollRef = useRef(null);

  // Poll sim status while enabled
  useEffect(() => {
    if (simEnabled) {
      pollRef.current = setInterval(async () => {
        try {
          const s = await GetATCSimStatus();
          setSimStatus(s);
          if (!s.enabled) {
            setSimEnabled(false);
            clearInterval(pollRef.current);
          }
        } catch {}
      }, 1500);
    }
    return () => clearInterval(pollRef.current);
  }, [simEnabled]);

  const applyPreset = (p) => {
    setPreset(p.label);
    if (p.label !== 'Custom') {
      setDcoPhase1(p.dcoPhase1);
      setShapeBlocks(p.shapeBlocks);
      setDcoPhase2(p.dcoPhase2);
    }
  };

  const markCustom = () => setPreset('Custom');

  const handleStartSim = async () => {
    setIsStarting(true);
    try {
      await StartATCSimulation(dcoPhase1, shapeBlocks, dcoPhase2);
      const s = await GetATCSimStatus();
      setSimStatus(s);
      setSimEnabled(true);
    } catch (err) {
      alert(`Failed to start simulation: ${err}`);
    } finally {
      setIsStarting(false);
    }
  };

  const handleStopSim = async () => {
    try {
      await StopATCSimulation();
      setSimEnabled(false);
      setSimStatus({ enabled: false, total_injected: 0 });
    } catch (err) {
      alert(`Failed to stop simulation: ${err}`);
    }
  };

  const handleForcePing = async () => {
    if (!skuInput.trim()) {
      alert('Please enter at least one SKU/TCIN');
      return;
    }

    const tcins = skuInput
      .split('+')
      .map((s) => s.trim())
      .filter((s) => s);

    if (tcins.length === 0) {
      alert('No valid SKUs entered');
      return;
    }

    setIsLoading(true);
    try {
      await ForcePingSKU(tcins);
      if (tcins.length > 1) {
        alert(`Successfully pinged multi-cart: ${tcins.join(' + ')} (${tcins.length} SKUs)`);
      } else {
        alert(`Successfully pinged SKU ${tcins[0]}`);
      }
      setSkuInput('');
    } catch (err) {
      alert(`Failed to ping SKUs: ${err}`);
    } finally {
      setIsLoading(false);
    }
  };

  const totalPhases = dcoPhase1 + shapeBlocks + dcoPhase2;

  return (
    <div className="h-full flex flex-col bg-eclipse-bg">
      <div className="flex-1 overflow-auto p-6">
        <div className="max-w-4xl mx-auto">
          <h1 className="text-2xl font-bold text-eclipse-text mb-6">Tools & Utilities</h1>

          <div className="space-y-6">
            {/* Force Ping SKU */}
            <div className="bg-eclipse-bg-card border border-eclipse-border rounded-xl p-6 transition-all duration-300">
              <div className="flex items-start gap-4 mb-4">
                <div className="w-12 h-12 flex items-center justify-center rounded-xl bg-eclipse-purple/15 border border-eclipse-purple/30">
                  <Send size={24} className="text-eclipse-purple" strokeWidth={2} />
                </div>
                <div className="flex-1">
                  <div className="flex items-center justify-between mb-2">
                    <h2 className="text-lg font-semibold text-eclipse-text">Force Ping SKU</h2>
                    {!forcePingDetached && (
                      <button
                        onClick={onDetachForcePing}
                        className="flex items-center gap-1.5 px-2.5 py-1 text-[0.6875rem] text-eclipse-text-secondary hover:text-eclipse-text bg-eclipse-bg border border-eclipse-border hover:border-eclipse-purple/30 rounded-lg transition-colors"
                        title="Pop out as floating panel"
                      >
                        <ExternalLink size={12} />
                        Pop Out
                      </button>
                    )}
                  </div>

                  {forcePingDetached ? (
                    <p className="text-sm text-eclipse-text-dim">
                      Force Ping is running as a floating panel. Close it to dock it back here.
                    </p>
                  ) : (
                    <>
                      <p className="text-sm text-eclipse-text-secondary mb-4">
                        Manually trigger a stock alert for testing. Use + to chain SKUs into a multi-cart
                        checkout (all SKUs carted together with retry logic).
                      </p>
                      <textarea
                        value={skuInput}
                        onChange={(e) => setSkuInput(e.target.value)}
                        placeholder="Enter SKUs/TCINs (use + for multi-cart)&#10;Single: 12345678&#10;Multi-cart: 12345678+87654321+11223344"
                        rows={3}
                        className="w-full bg-eclipse-slate border border-eclipse-border rounded-lg px-4 py-2 text-eclipse-text focus:border-eclipse-purple focus:ring-2 focus:ring-eclipse-purple/20 focus:outline-none transition-all duration-200 mb-3"
                      />
                      <button
                        onClick={handleForcePing}
                        disabled={isLoading}
                        className="flex items-center gap-2 px-4 py-2 bg-eclipse-purple hover:bg-eclipse-purple-dark text-white rounded-lg shadow-sm hover:-translate-y-0.5 transition-all duration-200 disabled:opacity-50 disabled:cursor-not-allowed"
                      >
                        <Send size={18} />
                        {isLoading ? 'Pinging...' : 'Force Ping'}
                      </button>
                    </>
                  )}
                </div>
              </div>
            </div>

            {/* ATC Retry Simulation */}
            <div className={`bg-eclipse-bg-card border rounded-xl p-6 transition-all duration-300 ${simEnabled ? 'border-yellow-500/40' : 'border-eclipse-border'}`}>
              <div className="flex items-start gap-4">
                <div className={`w-12 h-12 flex items-center justify-center rounded-xl border transition-all duration-300 ${simEnabled ? 'bg-yellow-500/15 border-yellow-500/40' : 'bg-eclipse-purple/15 border-eclipse-purple/30'}`}>
                  <FlaskConical size={24} className={simEnabled ? 'text-yellow-400' : 'text-eclipse-purple'} strokeWidth={2} />
                </div>
                <div className="flex-1">
                  <div className="flex items-center gap-3 mb-2">
                    <h2 className="text-lg font-semibold text-eclipse-text">ATC Retry Simulation</h2>
                    {simEnabled && (
                      <span className="flex items-center gap-1.5 px-2.5 py-0.5 bg-yellow-500/10 border border-yellow-500/30 rounded-full text-xs text-yellow-400 font-medium">
                        <span className="w-1.5 h-1.5 rounded-full bg-yellow-400 animate-pulse" />
                        ACTIVE &mdash; {simStatus.total_injected} calls injected
                      </span>
                    )}
                  </div>

                  <p className="text-sm text-eclipse-text-secondary mb-4">
                    Injects synthetic DCO (429) and shape block (401) responses into the ATC retry path.
                    Tasks use real TLS to Target — only the response seen by the retry logic is controlled.
                    Applies to tasks <strong className="text-eclipse-text">started after enabling</strong>.
                    Check <code className="text-xs bg-eclipse-slate px-1 py-0.5 rounded">checkout_attempts_*.log</code> for{' '}
                    <code className="text-xs bg-eclipse-slate px-1 py-0.5 rounded">[SIM-ATC]</code> lines.
                  </p>

                  {/* Preset selector */}
                  <div className="mb-4">
                    <label className="block text-xs font-medium text-eclipse-text-secondary mb-2">Scenario Preset</label>
                    <div className="flex gap-2 flex-wrap">
                      {PRESETS.map((p) => (
                        <button
                          key={p.label}
                          onClick={() => applyPreset(p)}
                          disabled={simEnabled}
                          className={`px-3 py-1.5 text-xs rounded-lg border transition-colors disabled:opacity-40 disabled:cursor-not-allowed ${
                            preset === p.label
                              ? 'bg-eclipse-purple text-white border-eclipse-purple'
                              : 'bg-eclipse-bg border-eclipse-border text-eclipse-text-secondary hover:border-eclipse-purple/50 hover:text-eclipse-text'
                          }`}
                        >
                          {p.label}
                        </button>
                      ))}
                    </div>
                  </div>

                  {/* Phase count inputs */}
                  <div className="grid grid-cols-3 gap-4 mb-5">
                    <div>
                      <label className="block text-xs font-medium text-eclipse-text-secondary mb-1.5">
                        DCO Phase 1
                      </label>
                      <input
                        type="number"
                        min="0"
                        max="20"
                        value={dcoPhase1}
                        disabled={simEnabled}
                        onChange={(e) => { setDcoPhase1(Math.max(0, +e.target.value)); markCustom(); }}
                        className="w-full bg-eclipse-slate border border-eclipse-border rounded-lg px-3 py-1.5 text-sm text-eclipse-text focus:border-eclipse-purple focus:outline-none disabled:opacity-40 disabled:cursor-not-allowed"
                      />
                      <p className="text-[0.65rem] text-eclipse-text-dim mt-1">
                        Per-proxy DCO exhaustions before shape block
                      </p>
                    </div>
                    <div>
                      <label className="block text-xs font-medium text-eclipse-text-secondary mb-1.5">
                        Shape Blocks
                      </label>
                      <input
                        type="number"
                        min="0"
                        max="10"
                        value={shapeBlocks}
                        disabled={simEnabled}
                        onChange={(e) => { setShapeBlocks(Math.max(0, +e.target.value)); markCustom(); }}
                        className="w-full bg-eclipse-slate border border-eclipse-border rounded-lg px-3 py-1.5 text-sm text-eclipse-text focus:border-eclipse-purple focus:outline-none disabled:opacity-40 disabled:cursor-not-allowed"
                      />
                      <p className="text-[0.65rem] text-eclipse-text-dim mt-1">
                        AUTH_DENIED 401 injections (proxy+cookie rotate)
                      </p>
                    </div>
                    <div>
                      <label className="block text-xs font-medium text-eclipse-text-secondary mb-1.5">
                        DCO Phase 2
                      </label>
                      <input
                        type="number"
                        min="0"
                        max="20"
                        value={dcoPhase2}
                        disabled={simEnabled}
                        onChange={(e) => { setDcoPhase2(Math.max(0, +e.target.value)); markCustom(); }}
                        className="w-full bg-eclipse-slate border border-eclipse-border rounded-lg px-3 py-1.5 text-sm text-eclipse-text focus:border-eclipse-purple focus:outline-none disabled:opacity-40 disabled:cursor-not-allowed"
                      />
                      <p className="text-[0.65rem] text-eclipse-text-dim mt-1">
                        DCO after shape block, then real response
                      </p>
                    </div>
                  </div>

                  {/* Sequence summary */}
                  {totalPhases > 0 && (
                    <div className="flex items-center gap-1.5 mb-5 flex-wrap">
                      {dcoPhase1 > 0 && (
                        <span className="px-2 py-0.5 bg-orange-500/10 border border-orange-500/25 rounded text-xs text-orange-400">
                          {dcoPhase1}× DCO
                        </span>
                      )}
                      {dcoPhase1 > 0 && (shapeBlocks > 0 || dcoPhase2 > 0) && (
                        <span className="text-xs text-eclipse-text-dim">→</span>
                      )}
                      {shapeBlocks > 0 && (
                        <span className="px-2 py-0.5 bg-red-500/10 border border-red-500/25 rounded text-xs text-red-400">
                          {shapeBlocks}× Shape Block
                        </span>
                      )}
                      {shapeBlocks > 0 && dcoPhase2 > 0 && (
                        <span className="text-xs text-eclipse-text-dim">→</span>
                      )}
                      {dcoPhase2 > 0 && (
                        <span className="px-2 py-0.5 bg-orange-500/10 border border-orange-500/25 rounded text-xs text-orange-400">
                          {dcoPhase2}× DCO
                        </span>
                      )}
                      <span className="text-xs text-eclipse-text-dim">→</span>
                      <span className="px-2 py-0.5 bg-green-500/10 border border-green-500/25 rounded text-xs text-green-400">
                        Real response
                      </span>
                    </div>
                  )}

                  {/* Start / Stop */}
                  <div className="flex items-center gap-3">
                    {!simEnabled ? (
                      <button
                        onClick={handleStartSim}
                        disabled={isStarting || totalPhases === 0}
                        className="flex items-center gap-2 px-4 py-2 bg-yellow-500/80 hover:bg-yellow-500 text-black font-medium rounded-lg shadow-sm hover:-translate-y-0.5 transition-all duration-200 disabled:opacity-50 disabled:cursor-not-allowed disabled:translate-y-0"
                      >
                        <Play size={16} />
                        {isStarting ? 'Starting…' : 'Start Simulation'}
                      </button>
                    ) : (
                      <button
                        onClick={handleStopSim}
                        className="flex items-center gap-2 px-4 py-2 bg-red-500/80 hover:bg-red-500 text-white font-medium rounded-lg shadow-sm hover:-translate-y-0.5 transition-all duration-200"
                      >
                        <Square size={16} />
                        Stop Simulation
                      </button>
                    )}
                    {totalPhases === 0 && !simEnabled && (
                      <p className="text-xs text-eclipse-text-dim">Set at least one phase count to enable</p>
                    )}
                  </div>
                </div>
              </div>
            </div>

            {/* Info Section */}
            <div className="bg-eclipse-bg-card border border-eclipse-border rounded-xl p-4">
              <h3 className="text-sm font-semibold text-eclipse-text mb-2">About These Tools</h3>
              <ul className="text-xs text-eclipse-text-secondary space-y-1">
                <li>• Force Ping: Useful for testing task responses without waiting for real stock alerts</li>
                <li>• Multi-cart: Use + to chain SKUs (e.g. sku1+sku2) — all items carted together with full retry logic</li>
                <li>• Retry Simulation: Injects 429/401 errors to verify retry logic; check checkout_attempts_*.log for [SIM-ATC] lines</li>
              </ul>
            </div>
          </div>
        </div>
      </div>
    </div>
  );
}

export default ToolsPage;
