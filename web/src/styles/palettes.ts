import { themeInfo } from './themes.ts'

// These are build inputs, never shipped as JavaScript. The shared opacity
// rules and the OS fallback are expanded into plain CSS before Tailwind runs.
const palettes = {
  'light': {
    bg: '#fbfbfa', panel: '#f4f4f2', surface: '#ffffff', elevated: '#ffffff',
    line: '#e6e5e1', 'line-strong': '#d2d1cc', fg: '#1d1d20', muted: '#5f5f66', dim: '#83838b',
    accent: '#6d50f0', 'on-accent': '#ffffff', danger: '#c53636', warning: '#9a5f0c', success: '#1f7d48',
    code: '#f3f2ee', user: '#eae6f9', selected: '#352c5e',
    'hl-keyword': '#9a3fc8', 'hl-string': '#257a3e', 'hl-number': '#a65405',
    'hl-title': '#2563c4', 'hl-type': '#a83d84', 'hl-comment': '#7a7a82',
  },
  'dark': {
    bg: '#111113', panel: '#161619', surface: '#1b1b1f', elevated: '#232328',
    line: '#2a2a30', 'line-strong': '#3a3a42', fg: '#e9e9ec', muted: '#a1a1aa', dim: '#76767f',
    accent: '#a08cff', 'on-accent': '#141218', danger: '#f17a7a', warning: '#e6b866', success: '#6fcf94',
    code: '#18181c', user: '#29263b', selected: '#d3cdf2',
    'hl-keyword': '#d29cf5', 'hl-string': '#8fd19e', 'hl-number': '#f0b46b',
    'hl-title': '#82aaff', 'hl-type': '#f19ccb', 'hl-comment': '#7d7d87',
  },
  'catppuccin-latte': {
    bg: '#eff1f5', panel: '#e6e9ef', surface: '#f7f8fa', elevated: '#ffffff',
    line: '#dce0e8', 'line-strong': '#bcc0cc', fg: '#4c4f69', muted: '#5c5f77', dim: '#7c7f93',
    accent: '#8839ef', 'on-accent': '#ffffff', danger: '#d20f39', warning: '#b0650a', success: '#2f7f1f',
    code: '#e6e9ef', user: '#e3dbf4', selected: '#5e4891',
    'hl-keyword': '#8337e5', 'hl-string': '#2b751d', 'hl-number': '#ad470a',
    'hl-title': '#1c5ee2', 'hl-type': '#bc2f4c', 'hl-comment': '#6c6f85',
  },
  'gruvbox-light': {
    bg: '#fbf1c7', panel: '#f2e5bc', surface: '#f9f5d7', elevated: '#fdf8e1',
    line: '#e6d6a8', 'line-strong': '#d5c4a1', fg: '#3c3836', muted: '#504945', dim: '#7c6f64',
    accent: '#af3a03', 'on-accent': '#fbf1c7', danger: '#9d0006', warning: '#a05e08', success: '#6a6509',
    code: '#f2e5bc', user: '#f2dbaf', selected: '#5f3927',
    'hl-keyword': '#9d0006', 'hl-string': '#6a6509', 'hl-number': '#8f3f71',
    'hl-title': '#076678', 'hl-type': '#945608', 'hl-comment': '#7c6f64',
  },
  'solarized-light': {
    bg: '#fdf6e3', panel: '#eee8d5', surface: '#fffbee', elevated: '#fffdf6',
    line: '#e4ddc6', 'line-strong': '#d3cbb1', fg: '#3b4d54', muted: '#546a70', dim: '#6e8086',
    accent: '#1f6fa8', 'on-accent': '#fdf6e3', danger: '#c42b28', warning: '#8a6800', success: '#5f6d00',
    code: '#eee8d5', user: '#e2e6dc', selected: '#33576d',
    'hl-keyword': '#5f6d00', 'hl-string': '#18746d', 'hl-number': '#b02a6c',
    'hl-title': '#1e6ba1', 'hl-type': '#846400', 'hl-comment': '#6e8086',
  },
  'rose-pine-dawn': {
    bg: '#faf4ed', panel: '#f2e9e1', surface: '#fffaf3', elevated: '#fffaf3',
    line: '#e9e0d6', 'line-strong': '#cecacd', fg: '#575279', muted: '#6a6681', dim: '#7f7a96',
    accent: '#7a6399', 'on-accent': '#fffaf3', danger: '#a5566d', warning: '#a86512', success: '#286983',
    code: '#f2e9e1', user: '#ebe3e3', selected: '#625783',
    'hl-keyword': '#286983', 'hl-string': '#95590f', 'hl-number': '#995468',
    'hl-title': '#386e78', 'hl-type': '#755f93', 'hl-comment': '#797593',
  },
  'github-light': {
    bg: '#ffffff', panel: '#f6f8fa', surface: '#ffffff', elevated: '#ffffff',
    line: '#d8dee4', 'line-strong': '#c4ccd4', fg: '#1f2328', muted: '#59636e', dim: '#6e7781',
    accent: '#0969da', 'on-accent': '#ffffff', danger: '#d1242f', warning: '#9a6700', success: '#1a7f37',
    code: '#f6f8fa', user: '#e1edfb', selected: '#18385d',
    'hl-keyword': '#cf222e', 'hl-string': '#0a3069', 'hl-number': '#0550ae',
    'hl-title': '#8250df', 'hl-type': '#953800', 'hl-comment': '#59636e',
  },
  'tokyo-night': {
    bg: '#1a1b26', panel: '#16161e', surface: '#1f2335', elevated: '#24283b',
    line: '#292e42', 'line-strong': '#3b4261', fg: '#c0caf5', muted: '#a9b1d6', dim: '#737aa2',
    accent: '#7aa2f7', 'on-accent': '#1a1b26', danger: '#f7768e', warning: '#e0af68', success: '#9ece6a',
    code: '#16161e', user: '#2a324a', selected: '#abbef6',
    'hl-keyword': '#bb9af7', 'hl-string': '#9ece6a', 'hl-number': '#ff9e64',
    'hl-title': '#7aa2f7', 'hl-type': '#2ac3de', 'hl-comment': '#737aa2',
  },
  'catppuccin-mocha': {
    bg: '#1e1e2e', panel: '#181825', surface: '#242436', elevated: '#313244',
    line: '#313244', 'line-strong': '#45475a', fg: '#cdd6f4', muted: '#a6adc8', dim: '#7f849c',
    accent: '#cba6f7', 'on-accent': '#1e1e2e', danger: '#f38ba8', warning: '#f9e2af', success: '#a6e3a1',
    code: '#181825', user: '#3b3550', selected: '#ccc8f5',
    'hl-keyword': '#cba6f7', 'hl-string': '#a6e3a1', 'hl-number': '#fab387',
    'hl-title': '#89b4fa', 'hl-type': '#f9e2af', 'hl-comment': '#7f849c',
  },
  'nord': {
    bg: '#2e3440', panel: '#2a2f3a', surface: '#343b48', elevated: '#3b4252',
    line: '#3b4252', 'line-strong': '#4c566a', fg: '#eceff4', muted: '#c2cad6', dim: '#8f9ab0',
    accent: '#88c0d0', 'on-accent': '#2e3440', danger: '#d27b83', warning: '#ebcb8b', success: '#a3be8c',
    code: '#292e39', user: '#3d4c58', selected: '#cee1e9',
    'hl-keyword': '#81a1c1', 'hl-string': '#a3be8c', 'hl-number': '#b48ead',
    'hl-title': '#88c0d0', 'hl-type': '#8fbcbb', 'hl-comment': '#8f9ab0',
  },
  'dracula': {
    bg: '#282a36', panel: '#21222c', surface: '#2e303e', elevated: '#343746',
    line: '#343746', 'line-strong': '#44475a', fg: '#f8f8f2', muted: '#b6b7c8', dim: '#9296ab',
    accent: '#bd93f9', 'on-accent': '#282a36', danger: '#ff5555', warning: '#f1fa8c', success: '#50fa7b',
    code: '#21222c', user: '#413c57', selected: '#e6daf4',
    'hl-keyword': '#ff79c6', 'hl-string': '#f1fa8c', 'hl-number': '#bd93f9',
    'hl-title': '#50fa7b', 'hl-type': '#8be9fd', 'hl-comment': '#8a95c4',
  },
  'gruvbox-dark': {
    bg: '#282828', panel: '#1d2021', surface: '#32302f', elevated: '#3c3836',
    line: '#3c3836', 'line-strong': '#504945', fg: '#ebdbb2', muted: '#bdae93', dim: '#a89984',
    accent: '#fe8019', 'on-accent': '#282828', danger: '#fb4934', warning: '#fabd2f', success: '#b8bb26',
    code: '#1d2021', user: '#4c3725', selected: '#f1c084',
    'hl-keyword': '#fb4934', 'hl-string': '#b8bb26', 'hl-number': '#d3869b',
    'hl-title': '#8ec07c', 'hl-type': '#fabd2f', 'hl-comment': '#928374',
  },
  'solarized-dark': {
    bg: '#002b36', panel: '#00252e', surface: '#073642', elevated: '#0a3f4c',
    line: '#0d4250', 'line-strong': '#1f5866', fg: '#e0e7df', muted: '#97a5a5', dim: '#839496',
    accent: '#2aa198', 'on-accent': '#002b36', danger: '#ff7771', warning: '#d4a72c', success: '#92ae20',
    code: '#00252e', user: '#073f47', selected: '#a9d2ca',
    'hl-keyword': '#92a400', 'hl-string': '#2aa198', 'hl-number': '#e0609a',
    'hl-title': '#4aa3df', 'hl-type': '#d4a72c', 'hl-comment': '#839496',
  },
  'one-dark': {
    bg: '#282c34', panel: '#21252b', surface: '#2c313a', elevated: '#323842',
    line: '#363c47', 'line-strong': '#4b5263', fg: '#d7dae0', muted: '#abb2bf', dim: '#8892a3',
    accent: '#61afef', 'on-accent': '#21252b', danger: '#e06c75', warning: '#e5c07b', success: '#98c379',
    code: '#21252b', user: '#324254', selected: '#b4cde5',
    'hl-keyword': '#c678dd', 'hl-string': '#98c379', 'hl-number': '#d19a66',
    'hl-title': '#61afef', 'hl-type': '#e5c07b', 'hl-comment': '#7f848e',
  },
  'rose-pine': {
    bg: '#191724', panel: '#1f1d2e', surface: '#1f1d2e', elevated: '#26233a',
    line: '#26233a', 'line-strong': '#403d52', fg: '#e0def4', muted: '#908caa', dim: '#7d7896',
    accent: '#c4a7e7', 'on-accent': '#191724', danger: '#eb6f92', warning: '#f6c177', success: '#9ccfd8',
    code: '#1f1d2e', user: '#362f45', selected: '#d8cdf0',
    'hl-keyword': '#c4a7e7', 'hl-string': '#f6c177', 'hl-number': '#ebbcba',
    'hl-title': '#9ccfd8', 'hl-type': '#3e8fb0', 'hl-comment': '#908caa',
  },
  'github-dark': {
    bg: '#0d1117', panel: '#010409', surface: '#161b22', elevated: '#1c2128',
    line: '#21262d', 'line-strong': '#30363d', fg: '#e6edf3', muted: '#b1bac4', dim: '#8b949e',
    accent: '#58a6ff', 'on-accent': '#0d1117', danger: '#f85149', warning: '#d29922', success: '#3fb950',
    code: '#161b22', user: '#1a2a3e', selected: '#bbd8f7',
    'hl-keyword': '#ff7b72', 'hl-string': '#a5d6ff', 'hl-number': '#79c0ff',
    'hl-title': '#d2a8ff', 'hl-type': '#ffa657', 'hl-comment': '#8b949e',
  },
}

function translucent(hex: string, opacity: number) {
  const rgb = [1, 3, 5].map(i => parseInt(hex.slice(i, i + 2), 16))
  return `rgb(${rgb.join(' ')} / ${opacity})`
}

function declarations(id: keyof typeof palettes) {
  const dark = themeInfo(id)!.dark
  const colors = palettes[id]
  const soft = new Map([
    ['accent', dark ? 0.16 : 0.12], ['danger', dark ? 0.14 : 0.1],
    ['warning', 0.14], ['success', dark ? 0.13 : 0.1],
  ])
  const rules: string[] = []
  for (const [key, color] of Object.entries(colors)) {
    if (key === 'selected') {
      rules.push(`--mg-hover: ${dark ? 'rgb(255 255 255 / 0.05)' : 'rgb(0 0 0 / 0.045)'};`)
      rules.push(`--mg-selected: ${translucent(color, dark ? 0.12 : 0.085)};`)
      rules.push(`--mg-shadow: rgb(0 0 0 / ${dark ? 0.45 : 0.14});`)
      continue
    }
    rules.push(`--mg-${key}: ${color};`)
    const opacity = soft.get(key)
    if (opacity) rules.push(`--mg-${key}-soft: ${translucent(color, opacity)};`)
  }
  rules.push(`color-scheme: ${dark ? 'dark' : 'light'};`)
  return rules.join('\n')
}

export function withPalettes(css: string): string {
  const blocks = (Object.keys(palettes) as (keyof typeof palettes)[]).map(id => {
    const body = declarations(id)
    const selector = (id === 'light' ? ':root, ' : '') + `[data-palette='${id}']`
    const fallback = id === 'dark' ? `@media (prefers-color-scheme: dark) { :root:not([data-palette]) { ${body} } }` : ''
    return `${selector} { ${body} }\n${fallback}`
  })
  return css.replace('/* @palettes */', blocks.join('\n'))
}
