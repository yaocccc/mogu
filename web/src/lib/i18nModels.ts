import { t } from './i18n'

export const noUsableModels = () => t('No usable models', '没有可用模型')
export const checkModelHost = () => t(
  'Run mogud doctor on the daemon host and check the configured backends.',
  '请在 daemon 主机上运行 mogud doctor，并检查后端配置。',
)
export const chooseModel = () => t('Choose a model in /model before sending.', '发送前请在 /model 中选择模型。')
