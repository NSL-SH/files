// What the server says about itself, read once at startup.
import { api } from './api'

export interface Shortcut {
  name: string
  path: string
}

interface ServerConfig {
  hostRoot?: boolean
  roots?: Shortcut[]
}

class Settings {
  /** The tree is a whole server's "/", as root (HOST_ROOT on the server). */
  hostRoot = $state(false)
  /** The sidebar shortcuts. The server only sends folders that exist. */
  roots = $state<Shortcut[]>([{ name: 'DATA', path: '/' }])

  async load() {
    try {
      const c = await api.get<ServerConfig>('/api/config')
      this.hostRoot = c.hostRoot ?? false
      if (c.roots?.length) this.roots = c.roots
      if (this.hostRoot) document.title = 'Files (root)'
    } catch {
      // The sidebar keeps its one entry; the listing reports the real problem.
    }
  }
}

export const settings = new Settings()
