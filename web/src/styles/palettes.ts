import { themeInfo } from './themes.ts'

// These are build inputs, never shipped as JavaScript. The shared opacity
// rules and the OS fallback are expanded into plain CSS before Tailwind runs.
// Each group has one color per token, in the order below.
const tokens = {
  base: ['bg', 'panel', 'surface', 'elevated', 'line', 'line-strong', 'fg', 'muted', 'dim'],
  ui: ['accent', 'on-accent', 'danger', 'warning', 'success', 'code', 'user', 'selected'],
  syntax: ['hl-keyword', 'hl-string', 'hl-number', 'hl-title', 'hl-type', 'hl-comment'],
} as const

type Colors<T extends readonly string[]> = { [K in keyof T]: `#${string}` }
type Palette = { [K in keyof typeof tokens]: Colors<(typeof tokens)[K]> }

// A completed task stays green even in palettes with blue or gold status colors.
const taskCheck = { light: '#1f7d48', dark: '#6fcf94' } as const

const palettes = {
  'light': {
    base: ['#fbfbfa', '#f4f4f2', '#ffffff', '#ffffff', '#e6e5e1', '#d2d1cc', '#1d1d20', '#5f5f66', '#83838b'],
    ui: ['#6d50f0', '#ffffff', '#c53636', '#9a5f0c', taskCheck.light, '#f3f2ee', '#eae6f9', '#352c5e'],
    syntax: ['#9a3fc8', '#257a3e', '#a65405', '#2563c4', '#a83d84', '#7a7a82'],
  },
  'dark': {
    base: ['#111113', '#161619', '#1b1b1f', '#232328', '#2a2a30', '#3a3a42', '#e9e9ec', '#a1a1aa', '#76767f'],
    ui: ['#a08cff', '#141218', '#f17a7a', '#e6b866', taskCheck.dark, '#18181c', '#29263b', '#d3cdf2'],
    syntax: ['#d29cf5', '#8fd19e', '#f0b46b', '#82aaff', '#f19ccb', '#7d7d87'],
  },
  'catppuccin-latte': {
    base: ['#eff1f5', '#e6e9ef', '#f7f8fa', '#ffffff', '#dce0e8', '#bcc0cc', '#4c4f69', '#5c5f77', '#7c7f93'],
    ui: ['#8839ef', '#ffffff', '#d20f39', '#b0650a', '#2f7f1f', '#e6e9ef', '#e3dbf4', '#5e4891'],
    syntax: ['#8337e5', '#2b751d', '#ad470a', '#1c5ee2', '#bc2f4c', '#6c6f85'],
  },
  'gruvbox-light': {
    base: ['#fbf1c7', '#f2e5bc', '#f9f5d7', '#fdf8e1', '#e6d6a8', '#d5c4a1', '#3c3836', '#504945', '#7c6f64'],
    ui: ['#af3a03', '#fbf1c7', '#9d0006', '#a05e08', '#6a6509', '#f2e5bc', '#f2dbaf', '#5f3927'],
    syntax: ['#9d0006', '#6a6509', '#8f3f71', '#076678', '#945608', '#7c6f64'],
  },
  'solarized-light': {
    base: ['#fdf6e3', '#eee8d5', '#fffbee', '#fffdf6', '#e4ddc6', '#d3cbb1', '#3b4d54', '#546a70', '#6e8086'],
    ui: ['#1f6fa8', '#fdf6e3', '#c42b28', '#8a6800', '#5f6d00', '#eee8d5', '#e2e6dc', '#33576d'],
    syntax: ['#5f6d00', '#18746d', '#b02a6c', '#1e6ba1', '#846400', '#6e8086'],
  },
  'rose-pine-dawn': {
    base: ['#faf4ed', '#f2e9e1', '#fffaf3', '#fffaf3', '#e9e0d6', '#cecacd', '#575279', '#6a6681', '#7f7a96'],
    ui: ['#7a6399', '#fffaf3', '#a5566d', '#a86512', '#286983', '#f2e9e1', '#ebe3e3', '#625783'],
    syntax: ['#286983', '#95590f', '#995468', '#386e78', '#755f93', '#797593'],
  },
  'github-light': {
    base: ['#ffffff', '#f6f8fa', '#ffffff', '#ffffff', '#d8dee4', '#c4ccd4', '#1f2328', '#59636e', '#6e7781'],
    ui: ['#0969da', '#ffffff', '#d1242f', '#9a6700', '#1a7f37', '#f6f8fa', '#e1edfb', '#18385d'],
    syntax: ['#cf222e', '#0a3069', '#0550ae', '#8250df', '#953800', '#59636e'],
  },
  'tokyo-night': {
    base: ['#1a1b26', '#16161e', '#1f2335', '#24283b', '#292e42', '#3b4261', '#c0caf5', '#a9b1d6', '#737aa2'],
    ui: ['#7aa2f7', '#1a1b26', '#f7768e', '#e0af68', '#9ece6a', '#16161e', '#2a324a', '#abbef6'],
    syntax: ['#bb9af7', '#9ece6a', '#ff9e64', '#7aa2f7', '#2ac3de', '#737aa2'],
  },
  'catppuccin-mocha': {
    base: ['#1e1e2e', '#181825', '#242436', '#313244', '#313244', '#45475a', '#cdd6f4', '#a6adc8', '#7f849c'],
    ui: ['#cba6f7', '#1e1e2e', '#f38ba8', '#f9e2af', '#a6e3a1', '#181825', '#3b3550', '#ccc8f5'],
    syntax: ['#cba6f7', '#a6e3a1', '#fab387', '#89b4fa', '#f9e2af', '#7f849c'],
  },
  'nord': {
    base: ['#2e3440', '#2a2f3a', '#343b48', '#3b4252', '#3b4252', '#4c566a', '#eceff4', '#c2cad6', '#8f9ab0'],
    ui: ['#88c0d0', '#2e3440', '#d27b83', '#ebcb8b', '#a3be8c', '#292e39', '#3d4c58', '#cee1e9'],
    syntax: ['#81a1c1', '#a3be8c', '#b48ead', '#88c0d0', '#8fbcbb', '#8f9ab0'],
  },
  'dracula': {
    base: ['#282a36', '#21222c', '#2e303e', '#343746', '#343746', '#44475a', '#f8f8f2', '#b6b7c8', '#9296ab'],
    ui: ['#bd93f9', '#282a36', '#ff5555', '#f1fa8c', '#50fa7b', '#21222c', '#413c57', '#e6daf4'],
    syntax: ['#ff79c6', '#f1fa8c', '#bd93f9', '#50fa7b', '#8be9fd', '#8a95c4'],
  },
  'gruvbox-dark': {
    base: ['#282828', '#1d2021', '#32302f', '#3c3836', '#3c3836', '#504945', '#ebdbb2', '#bdae93', '#a89984'],
    ui: ['#fe8019', '#282828', '#fb4934', '#fabd2f', '#b8bb26', '#1d2021', '#4c3725', '#f1c084'],
    syntax: ['#fb4934', '#b8bb26', '#d3869b', '#8ec07c', '#fabd2f', '#928374'],
  },
  'solarized-dark': {
    base: ['#002b36', '#00252e', '#073642', '#0a3f4c', '#0d4250', '#1f5866', '#e0e7df', '#97a5a5', '#839496'],
    ui: ['#2aa198', '#002b36', '#ff7771', '#d4a72c', '#92ae20', '#00252e', '#073f47', '#a9d2ca'],
    syntax: ['#92a400', '#2aa198', '#e0609a', '#4aa3df', '#d4a72c', '#839496'],
  },
  'one-dark': {
    base: ['#282c34', '#21252b', '#2c313a', '#323842', '#363c47', '#4b5263', '#d7dae0', '#abb2bf', '#8892a3'],
    ui: ['#61afef', '#21252b', '#e06c75', '#e5c07b', '#98c379', '#21252b', '#324254', '#b4cde5'],
    syntax: ['#c678dd', '#98c379', '#d19a66', '#61afef', '#e5c07b', '#7f848e'],
  },
  'rose-pine': {
    base: ['#191724', '#1f1d2e', '#1f1d2e', '#26233a', '#26233a', '#403d52', '#e0def4', '#908caa', '#7d7896'],
    ui: ['#c4a7e7', '#191724', '#eb6f92', '#f6c177', '#9ccfd8', '#1f1d2e', '#362f45', '#d8cdf0'],
    syntax: ['#c4a7e7', '#f6c177', '#ebbcba', '#9ccfd8', '#3e8fb0', '#908caa'],
  },
  'github-dark': {
    base: ['#0d1117', '#010409', '#161b22', '#1c2128', '#21262d', '#30363d', '#e6edf3', '#b1bac4', '#8b949e'],
    ui: ['#58a6ff', '#0d1117', '#f85149', '#d29922', '#3fb950', '#161b22', '#1a2a3e', '#bbd8f7'],
    syntax: ['#ff7b72', '#a5d6ff', '#79c0ff', '#d2a8ff', '#ffa657', '#8b949e'],
  },
} satisfies Record<string, Palette>

function translucent(hex: string, opacity: number) {
  const rgb = [1, 3, 5].map(i => parseInt(hex.slice(i, i + 2), 16))
  return `rgb(${rgb.join(' ')} / ${opacity})`
}

function declarations(id: keyof typeof palettes) {
  const dark = themeInfo(id)!.dark
  const groups = Object.keys(tokens) as (keyof Palette)[]
  const colors = groups.flatMap(group => tokens[group].map((key, i) => [key, palettes[id][group][i]]))
  const soft = new Map([
    ['accent', dark ? 0.16 : 0.12], ['danger', dark ? 0.14 : 0.1],
    ['warning', 0.14], ['success', dark ? 0.13 : 0.1],
  ])
  const rules: string[] = []
  for (const [key, color] of colors) {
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
  rules.push(`--mg-task-check: ${dark ? taskCheck.dark : taskCheck.light};`)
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
