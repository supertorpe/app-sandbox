// Central lucide-solid barrel.
//
// Import icons ONLY from here, never from 'lucide-solid' directly: the
// package's `solid` export condition resolves the root barrel to thousands of
// uncompiled per-icon modules, which the dev server then serves (and
// transforms) one by one — tens of seconds to interactive. Deep
// `lucide-solid/icons/*` imports load one small file per icon instead.
export { default as Activity } from 'lucide-solid/icons/activity'
export { default as CircleCheck } from 'lucide-solid/icons/circle-check'
export { default as Check } from 'lucide-solid/icons/check'
export { default as ExternalLink } from 'lucide-solid/icons/external-link'
export { default as Eye } from 'lucide-solid/icons/eye'
export { default as File } from 'lucide-solid/icons/file'
export { default as Folder } from 'lucide-solid/icons/folder'
export { default as FolderOpen } from 'lucide-solid/icons/folder-open'
export { default as Image } from 'lucide-solid/icons/package-open'
export { default as Languages } from 'lucide-solid/icons/languages'
export { default as LoaderCircle } from 'lucide-solid/icons/loader-circle'
export { default as Menu } from 'lucide-solid/icons/menu'
export { default as Monitor } from 'lucide-solid/icons/monitor'
export { default as Moon } from 'lucide-solid/icons/moon'
export { default as PanelLeft } from 'lucide-solid/icons/panel-left'
export { default as Pencil } from 'lucide-solid/icons/pencil'
export { default as Play } from 'lucide-solid/icons/play'
export { default as Rocket } from 'lucide-solid/icons/rocket'
export { default as Save } from 'lucide-solid/icons/save'
export { default as ScrollText } from 'lucide-solid/icons/scroll-text'
export { default as Search } from 'lucide-solid/icons/search'
export { default as Square } from 'lucide-solid/icons/square'
export { default as Stethoscope } from 'lucide-solid/icons/stethoscope'
export { default as Sun } from 'lucide-solid/icons/sun'
export { default as Trash2 } from 'lucide-solid/icons/trash'
export { default as Upload } from 'lucide-solid/icons/upload'
export { default as X } from 'lucide-solid/icons/x'

/** Shared icon box size for toolbar/nav buttons. */
export const ICON_CLASS = 'size-5 shrink-0'
