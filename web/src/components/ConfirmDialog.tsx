import type { JSX } from 'solid-js'
import { Show } from 'solid-js'
import { t } from '../i18n/index'

interface Props {
  open: boolean
  title: string
  message: string
  confirmLabel: string
  cancelLabel?: string
  danger?: boolean
  onConfirm: () => void
  onCancel: () => void
}

export default function ConfirmDialog(props: Props): JSX.Element {
  function onKeyDown(event: KeyboardEvent): void {
    if (event.key === 'Escape') props.onCancel()
  }

  return (
    <Show when={props.open}>
      <div
        class="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4"
        onClick={(event) => {
          if (event.target === event.currentTarget) props.onCancel()
        }}
        onKeyDown={onKeyDown}
      >
        <div
          role="dialog"
          aria-modal="true"
          aria-label={props.title}
          class="w-full max-w-md rounded-xl border border-[#ebebec] bg-white p-5 shadow-2xl dark:border-neutral-800 dark:bg-neutral-900"
        >
          <h2 class="text-base font-semibold text-[#000000] dark:text-neutral-100">{props.title}</h2>
          <p class="mt-2 text-sm text-[#3d4045] dark:text-neutral-400">{props.message}</p>
          <div class="mt-5 flex flex-wrap justify-end gap-2">
            <button type="button" class="btn btn-framed" onClick={props.onCancel}>
              {props.cancelLabel ?? t('explorer.cancel')}
            </button>
            <button
              type="button"
              class={props.danger ? 'btn btn-error' : 'btn btn-primary'}
              onClick={props.onConfirm}
            >
              {props.confirmLabel}
            </button>
          </div>
        </div>
      </div>
    </Show>
  )
}
