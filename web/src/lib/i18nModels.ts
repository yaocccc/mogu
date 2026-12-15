import { t } from './i18n'

export const noUsableModels = () => t('No usable models', '没有可用模型')
export const checkModelHost = () => t(
  'Run mogud doctor on the daemon host and check the configured Pi or Codex backend.',
  '请在 daemon 主机上运行 mogud doctor，并检查所配置的 Pi 或 Codex 后端。',
)
export const chooseModel = () => t('Choose a model in /model before sending.', '发送前请在 /model 中选择模型。')
