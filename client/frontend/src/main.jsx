import React from 'react'
import ReactDOM from 'react-dom/client'
import App from './App'
import { CookieProvider } from './contexts/CookieContext'
import './index.css'

ReactDOM.createRoot(document.getElementById('root')).render(
  <React.StrictMode>
    <CookieProvider>
      <App />
    </CookieProvider>
  </React.StrictMode>,
)
