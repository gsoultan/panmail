import React from 'react'
import ReactDOM from 'react-dom/client'
import App from './App.tsx'
import './index.css'

// A chunk that fails to load almost always means the gateway was upgraded and
// the old build's files are gone. Loading the page again picks up the new
// build; the guard stops a genuinely missing file from looping.
window.addEventListener('vite:preloadError', (event) => {
  const key = 'panmail:preload-reload'
  const last = Number(sessionStorage.getItem(key) ?? 0)
  if (Date.now() - last < 10_000) return
  sessionStorage.setItem(key, String(Date.now()))
  event.preventDefault()
  window.location.reload()
})

ReactDOM.createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    <App />
  </React.StrictMode>,
)
