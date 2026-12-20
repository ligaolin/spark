// 终端外观（配色主题 / 字体 / 行高 / 光标）的共享配置：
// SSH 终端与本地终端共用同一套预设，设置变更后即时生效。
import type { ITheme } from '@xterm/xterm'
import type { Theme } from './theme'

export const DEFAULT_TERMINAL_FONT_FAMILY = 'Cascadia Code, JetBrains Mono, Consolas, monospace'

const DARK_THEME: ITheme = {
  background: '#0f1115',
  foreground: '#d6d9e0',
  cursor: '#4f8cff',
  selectionBackground: '#2b3a55',
  selectionForeground: '#d6d9e0',
  black: '#1b1e24',
  red: '#e06c75',
  green: '#98c379',
  yellow: '#e5c07b',
  blue: '#61afef',
  magenta: '#c678dd',
  cyan: '#56b6c2',
  white: '#d6d9e0',
  brightBlack: '#5c6370',
  brightRed: '#ff7b86',
  brightGreen: '#b3d98f',
  brightYellow: '#f5d48f',
  brightBlue: '#7cc0f7',
  brightMagenta: '#d895e8',
  brightCyan: '#6fd0dc',
  brightWhite: '#ffffff',
}

const LIGHT_THEME: ITheme = {
  background: '#f8fafc',
  foreground: '#181d28',
  cursor: '#3b82f6',
  selectionBackground: '#cfe0ff',
  selectionForeground: '#181d28',
  // ANSI 0-7：亮背景下加深，确保可读
  black: '#2d333b',
  red: '#c93c3c',
  green: '#2f8050',
  yellow: '#806020',
  blue: '#3b6fd4',
  magenta: '#8b3fa0',
  cyan: '#2f8090',
  white: '#5b6678',
  brightBlack: '#6b7585',
  brightRed: '#e05555',
  brightGreen: '#3da060',
  brightYellow: '#9e8020',
  brightBlue: '#5588e8',
  brightMagenta: '#a855c0',
  brightCyan: '#3fa8b8',
  brightWhite: '#8b95a5',
}

const DRACULA_THEME: ITheme = {
  background: '#282a36',
  foreground: '#f8f8f2',
  cursor: '#f8f8f2',
  selectionBackground: '#44475a',
  selectionForeground: '#f8f8f2',
  black: '#21222c',
  red: '#ff5555',
  green: '#50fa7b',
  yellow: '#f1fa8c',
  blue: '#bd93f9',
  magenta: '#ff79c6',
  cyan: '#8be9fd',
  white: '#f8f8f2',
  brightBlack: '#6272a4',
  brightRed: '#ff6e6e',
  brightGreen: '#69ff94',
  brightYellow: '#ffffa5',
  brightBlue: '#d6acff',
  brightMagenta: '#ff92df',
  brightCyan: '#a4ffff',
  brightWhite: '#ffffff',
}

const SOLARIZED_DARK_THEME: ITheme = {
  background: '#002b36',
  foreground: '#839496',
  cursor: '#93a1a1',
  selectionBackground: '#073642',
  selectionForeground: '#eee8d5',
  black: '#073642',
  red: '#dc322f',
  green: '#859900',
  yellow: '#b58900',
  blue: '#268bd2',
  magenta: '#d33682',
  cyan: '#2aa198',
  white: '#eee8d5',
  brightBlack: '#586e75',
  brightRed: '#cb4b16',
  brightGreen: '#586e75',
  brightYellow: '#657b83',
  brightBlue: '#839496',
  brightMagenta: '#6c71c4',
  brightCyan: '#93a1a1',
  brightWhite: '#fdf6e3',
}

const NORD_THEME: ITheme = {
  background: '#2e3440',
  foreground: '#d8dee9',
  cursor: '#88c0d0',
  selectionBackground: '#434c5e',
  selectionForeground: '#eceff4',
  black: '#3b4252',
  red: '#bf616a',
  green: '#a3be8c',
  yellow: '#ebcb8b',
  blue: '#81a1c1',
  magenta: '#b48ead',
  cyan: '#88c0d0',
  white: '#e5e9f0',
  brightBlack: '#4c566a',
  brightRed: '#d08770',
  brightGreen: '#b8d49f',
  brightYellow: '#f0d79a',
  brightBlue: '#8fbcbb',
  brightMagenta: '#c79ac2',
  brightCyan: '#8fbcbb',
  brightWhite: '#eceff4',
}

export const terminalColorPresets: { id: string; label: string; dark?: boolean }[] = [
  { id: 'auto', label: '跟随应用主题' },
  { id: 'dark', label: '暗色（默认）', dark: true },
  { id: 'light', label: '亮色' },
  { id: 'dracula', label: 'Dracula', dark: true },
  { id: 'solarized-dark', label: 'Solarized Dark', dark: true },
  { id: 'nord', label: 'Nord', dark: true },
]

export function resolveTerminalTheme(appTheme: Theme, colorTheme: string): ITheme {
  switch (colorTheme) {
    case 'dark':
      return DARK_THEME
    case 'light':
      return LIGHT_THEME
    case 'dracula':
      return DRACULA_THEME
    case 'solarized-dark':
      return SOLARIZED_DARK_THEME
    case 'nord':
      return NORD_THEME
    case 'auto':
    default:
      return appTheme === 'light' ? LIGHT_THEME : DARK_THEME
  }
}
