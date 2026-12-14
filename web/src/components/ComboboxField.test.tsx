import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import ComboboxField from './ComboboxField'

const STORAGE_KEY = 'app-sandbox.custom.test-field'

describe('ComboboxField', () => {
  beforeEach(() => {
    localStorage.clear()
  })

  afterEach(() => {
    localStorage.clear()
  })

  it('renders presets and allows custom value', () => {
    const onInput = vi.fn()
    render(() => (
      <ComboboxField
        id="resolution"
        label="Resolution"
        value="1280x800x24"
        presets={['1280x800x24', '1920x1080x24']}
        storageKey="test-field"
        onInput={onInput}
      />
    ))

    const input = screen.getByLabelText('Resolution') as HTMLInputElement
    expect(input.value).toBe('1280x800x24')
    // Presets are exposed as datalist options.
    const listId = input.getAttribute('list')
    expect(listId).toBeTruthy()
    const list = document.getElementById(listId!) as HTMLDataListElement
    const options = Array.from(list.querySelectorAll('option')).map((o) => o.value)
    expect(options).toContain('1280x800x24')
    expect(options).toContain('1920x1080x24')

    // Typing a custom value calls onInput.
    fireEvent.input(input, { target: { value: '2560x1440x24' } })
    expect(onInput).toHaveBeenLastCalledWith('2560x1440x24')

    // Blur persists the custom value to localStorage.
    fireEvent.blur(input)
    const stored = JSON.parse(localStorage.getItem(STORAGE_KEY) ?? '[]') as string[]
    expect(stored).toContain('2560x1440x24')
  })

  it('persists custom values to localStorage and shows them', () => {
    localStorage.setItem(STORAGE_KEY, JSON.stringify(['1600x900x24', '800x600x24']))
    const onInput = vi.fn()
    render(() => (
      <ComboboxField
        id="resolution"
        label="Resolution"
        value=""
        presets={['1280x800x24']}
        storageKey="test-field"
        onInput={onInput}
      />
    ))

    const input = screen.getByLabelText('Resolution') as HTMLInputElement
    const list = document.getElementById(input.getAttribute('list')!) as HTMLDataListElement
    const options = Array.from(list.querySelectorAll('option')).map((o) => o.value)
    expect(options).toContain('1280x800x24')
    expect(options).toContain('1600x900x24')
    expect(options).toContain('800x600x24')
  })

  it('does not persist empty or preset values and dedupes custom values', () => {
    localStorage.setItem(STORAGE_KEY, JSON.stringify(['1600x900x24']))
    const onInput = vi.fn()
    render(() => (
      <ComboboxField
        id="resolution"
        label="Resolution"
        value="1280x800x24"
        presets={['1280x800x24', '1920x1080x24']}
        storageKey="test-field"
        onInput={onInput}
      />
    ))

    const input = screen.getByLabelText('Resolution') as HTMLInputElement

    // Preset value: should not be stored.
    fireEvent.blur(input)
    let stored = JSON.parse(localStorage.getItem(STORAGE_KEY) ?? '[]') as string[]
    expect(stored).toEqual(['1600x900x24'])

    // Empty value: should not be stored.
    fireEvent.input(input, { target: { value: '' } })
    fireEvent.blur(input)
    stored = JSON.parse(localStorage.getItem(STORAGE_KEY) ?? '[]') as string[]
    expect(stored).toEqual(['1600x900x24'])

    // Custom value: stored once, deduped.
    fireEvent.input(input, { target: { value: '2560x1440x24' } })
    fireEvent.blur(input)
    fireEvent.blur(input)
    stored = JSON.parse(localStorage.getItem(STORAGE_KEY) ?? '[]') as string[]
    expect(stored.filter((v) => v === '2560x1440x24')).toHaveLength(1)
    expect(stored[0]).toBe('2560x1440x24')
  })
})
