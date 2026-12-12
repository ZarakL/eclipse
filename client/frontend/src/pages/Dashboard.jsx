import React from 'react'
import { TrendingUp, DollarSign, XCircle, ShoppingCart, Package, Clock } from 'lucide-react'
import { BarChart, Bar, XAxis, YAxis, CartesianGrid, Tooltip, ResponsiveContainer } from 'recharts'

function Dashboard() {
  const metrics = [
    { label: 'Total Checkouts', value: '47', change: '+12.5%', icon: ShoppingCart, color: 'success' },
    { label: 'Total Spent', value: '$2,847', change: '+8.2%', icon: DollarSign, color: 'info' },
    { label: 'Failed Tasks', value: '12', change: '-5.1%', icon: XCircle, color: 'error' },
    { label: 'Pending', value: '8', change: '+2', icon: Clock, color: 'warning' },
  ]

  const chartData = [
    { day: 'Mon', checkouts: 2 },
    { day: 'Tue', checkouts: 5 },
    { day: 'Wed', checkouts: 8 },
    { day: 'Thu', checkouts: 4 },
    { day: 'Fri', checkouts: 12 },
    { day: 'Sat', checkouts: 7 },
    { day: 'Sun', checkouts: 3 },
  ]

  const recentActivity = [
    { product: 'Nike Dunk Low Retro', price: '$110.00', retailer: 'Nike', time: '2m ago', status: 'success' },
    { product: 'PS5 Console', price: '$499.99', retailer: 'Target', time: '15m ago', status: 'success' },
    { product: 'Jordan 1 High OG', price: '$170.00', retailer: 'Footlocker', time: '1h ago', status: 'failed' },
    { product: 'Supreme Box Logo', price: '$158.00', retailer: 'Supreme', time: '2h ago', status: 'success' },
  ]

  const getStatusColor = (status) => {
    return status === 'success' ? 'text-eclipse-success' : 'text-eclipse-error'
  }

  const getMetricColorClass = (color) => {
    const colors = {
      success: 'text-eclipse-success',
      info: 'text-eclipse-info',
      error: 'text-eclipse-error',
      warning: 'text-eclipse-warning',
    }
    return colors[color] || 'text-eclipse-purple'
  }

  return (
    <div className="h-full flex flex-col space-y-5">
      {/* Metric Cards */}
      <div className="grid grid-cols-4 gap-4">
        {metrics.map((metric, i) => {
          const Icon = metric.icon
          return (
            <div
              key={i}
              className="group relative bg-eclipse-bg-card border border-eclipse-border rounded-xl p-4 hover:-translate-y-0.5 transition-all duration-200 overflow-hidden"
            >
              {/* Subtle hover overlay */}
              <div className="absolute inset-0 bg-eclipse-purple/5 opacity-0 group-hover:opacity-100 transition-opacity duration-200"></div>

              <div className="relative flex items-start justify-between mb-3">
                <div className={`w-10 h-10 rounded-lg ${
                  metric.color === 'success' ? 'bg-eclipse-success/15' :
                  metric.color === 'info' ? 'bg-eclipse-info/15' :
                  metric.color === 'error' ? 'bg-eclipse-error/15' :
                  'bg-eclipse-warning/15'
                } flex items-center justify-center`}>
                  <Icon className={`w-5 h-5 ${getMetricColorClass(metric.color)}`} strokeWidth={2.5} />
                </div>
                <span className={`text-xs font-semibold px-2 py-0.5 rounded-md ${
                  metric.change.includes('+') ? 'bg-eclipse-success/15 text-eclipse-success' : 'bg-eclipse-error/15 text-eclipse-error'
                }`}>{metric.change}</span>
              </div>
              <div className="relative text-xs text-eclipse-text-secondary mb-1 font-medium">{metric.label}</div>
              <div className="relative text-2xl font-bold text-eclipse-text tracking-tight">{metric.value}</div>
            </div>
          )
        })}
      </div>

      {/* Chart Section */}
      <div className="bg-eclipse-bg-card border border-eclipse-border rounded-xl p-5">
        <div className="flex items-center justify-between mb-4">
          <div>
            <h3 className="text-base font-bold text-eclipse-text">Checkout Activity</h3>
            <p className="text-xs text-eclipse-text-secondary mt-0.5">Last 7 days</p>
          </div>
          <div className="px-3 py-1.5 bg-eclipse-purple/10 border border-eclipse-purple/20 rounded-lg">
            <span className="text-xs font-bold text-eclipse-purple">41 this week</span>
          </div>
        </div>
        <ResponsiveContainer width="100%" height={180}>
          <BarChart data={chartData} margin={{ top: 10, right: 10, left: -20, bottom: 0 }}>
            <defs>
              <linearGradient id="barGradient" x1="0" y1="0" x2="0" y2="1">
                <stop offset="0%" stopColor="var(--color-accent-light)" stopOpacity={1} />
                <stop offset="100%" stopColor="var(--color-accent-dark)" stopOpacity={0.8} />
              </linearGradient>
            </defs>
            <CartesianGrid strokeDasharray="3 3" stroke="#3A3A4A" strokeOpacity={0.3} vertical={false} />
            <XAxis
              dataKey="day"
              stroke="#5E5E6E"
              tick={{ fontSize: 11, fill: '#8E8E9E', fontWeight: 500 }}
              tickLine={false}
              axisLine={{ stroke: '#3A3A4A', strokeOpacity: 0.5 }}
            />
            <YAxis
              stroke="#5E5E6E"
              tick={{ fontSize: 11, fill: '#8E8E9E', fontWeight: 500 }}
              tickLine={false}
              axisLine={{ stroke: '#3A3A4A', strokeOpacity: 0.5 }}
            />
            <Tooltip
              contentStyle={{
                backgroundColor: '#2D2D3A',
                border: '1px solid var(--color-accent-border)',
                borderRadius: '8px',
                fontSize: '12px',
                padding: '8px 12px',
                boxShadow: '0 2px 8px rgba(0, 0, 0, 0.2)'
              }}
              labelStyle={{ color: '#E0E1DD', marginBottom: '4px', fontWeight: 600 }}
              cursor={{ fill: 'var(--color-accent-subtle)' }}
            />
            <Bar dataKey="checkouts" fill="url(#barGradient)" radius={[6, 6, 0, 0]} maxBarSize={40} />
          </BarChart>
        </ResponsiveContainer>
      </div>

      {/* Recent Activity */}
      <div className="bg-eclipse-bg-card border border-eclipse-border rounded-xl overflow-hidden">
        <div className="px-5 py-3.5 border-b border-eclipse-border">
          <h3 className="text-base font-bold text-eclipse-text">Recent Activity</h3>
        </div>
        <table className="w-full">
          <thead className="bg-eclipse-bg-elevated">
            <tr>
              <th className="px-5 py-2.5 text-left text-[10px] font-bold text-eclipse-text-secondary uppercase tracking-wider">Product</th>
              <th className="px-5 py-2.5 text-left text-[10px] font-bold text-eclipse-text-secondary uppercase tracking-wider">Price</th>
              <th className="px-5 py-2.5 text-left text-[10px] font-bold text-eclipse-text-secondary uppercase tracking-wider">Retailer</th>
              <th className="px-5 py-2.5 text-left text-[10px] font-bold text-eclipse-text-secondary uppercase tracking-wider">Time</th>
              <th className="px-5 py-2.5 text-left text-[10px] font-bold text-eclipse-text-secondary uppercase tracking-wider">Status</th>
            </tr>
          </thead>
          <tbody>
            {recentActivity.map((item, i) => (
              <tr key={i} className="border-t border-eclipse-border group hover:bg-eclipse-purple/5 transition-all duration-200">
                <td className="px-5 py-3">
                  <div className="flex items-center space-x-3">
                    <div className="w-9 h-9 bg-eclipse-bg-card rounded-lg flex items-center justify-center border border-eclipse-border group-hover:border-eclipse-purple/20 transition-all duration-200">
                      <Package className="w-4 h-4 text-eclipse-text-secondary group-hover:text-eclipse-purple transition-colors" />
                    </div>
                    <span className="text-sm font-medium text-eclipse-text">{item.product}</span>
                  </div>
                </td>
                <td className="px-5 py-3 text-sm font-bold text-eclipse-text">{item.price}</td>
                <td className="px-5 py-3 text-sm text-eclipse-text-secondary font-medium">{item.retailer}</td>
                <td className="px-5 py-3 text-xs text-eclipse-text-secondary font-medium">{item.time}</td>
                <td className="px-5 py-3">
                  <span className={`inline-flex items-center px-2.5 py-1 rounded-md text-xs font-bold capitalize ${
                    item.status === 'success'
                      ? 'bg-eclipse-success/15 text-eclipse-success border border-eclipse-success/30'
                      : 'bg-eclipse-error/15 text-eclipse-error border border-eclipse-error/30'
                  }`}>
                    {item.status}
                  </span>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  )
}

export default Dashboard
