// Access localStorage only through these helpers so corrupt JSON and
// private-mode/quota failures stay handled.
export function safeGet(key: string): string | null {
  try {
    return localStorage.getItem(key)
  } catch {
    return null
  }
}

export function safeSet(key: string, value: string): boolean {
  try {
    localStorage.setItem(key, value)
    return true
  } catch {
    return false
  }
}

export function safeRemove(key: string): boolean {
  try {
    localStorage.removeItem(key)
    return true
  } catch {
    return false
  }
}

export function saveJson(key: string, value: unknown): boolean {
  try {
    return safeSet(key, JSON.stringify(value))
  } catch {
    return false
  }
}

export function loadJson<T>(key: string, parse: (raw: unknown) => T | null): T | null {
  try {
    const raw = localStorage.getItem(key)
    if (!raw) return null
    return parse(JSON.parse(raw))
  } catch {
    return null
  }
}
