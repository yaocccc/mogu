import { Codes, type GitWorktree } from '@/protocol/types'
import { errorCode, errorMessage, isMoguError } from '@/protocol/errors'
import { baseName } from '@/lib/format'
import { t } from '@/lib/i18n'

export function displayBaseRef(ref?: string): string {
  if (!ref) return ''
  if (ref.startsWith('refs/heads/')) return ref.slice('refs/heads/'.length)
  if (ref.startsWith('refs/remotes/')) return ref.slice('refs/remotes/'.length)
  return ref
}

export function worktreeLabel(wt: GitWorktree): string {
  return wt.branch || (wt.head ? '@' + wt.head : baseName(wt.path))
}

export function unavailableLabel(reason?: string): string {
  if (reason === 'missing') return t('missing', '目录缺失')
  if (reason === 'no_subdir') return t('no project subdirectory', '缺少项目子目录')
  return reason ? t('unavailable', '不可用') : ''
}

/** Mirrors git check-ref-format for the common mistakes; the daemon decides. */
export function invalidBranchName(raw: string): boolean {
  const b = raw.trim()
  return !!b && (b.startsWith('-') || /[\s~^:?*[\]\\@{]|\.\./.test(b) || b.endsWith('/') || b.endsWith('.lock'))
}

const reasons: Record<string, [string, string]> = {
  not_git_repo: ['Directory is not a Git repository', '当前目录不是 Git 仓库'],
  unborn_head: ['Repository has no commits yet; cannot create a worktree', '仓库尚无提交，无法创建 Worktree'],
  invalid_branch: ['Invalid Git branch name', '无效的 Git 分支名'],
  branch_exists: ['Could not allocate an unused branch name', '无法分配未使用的分支名'],
  branch_checked_out: ['Branch is already checked out in another worktree; select it from the list instead', '该分支已在其他 Worktree 中检出，请直接在列表中选择它'],
  invalid_base_ref: ['Base branch or commit was not found', '未找到指定的基准分支或提交'],
  path_exists: ['Managed worktree path already exists', '托管 Worktree 目录已存在'],
  missing_subdir: ['Target branch does not contain this project\'s subdirectory', '目标分支不包含当前项目子目录'],
  worktree_failed: ['Failed to create Git worktree on the daemon host', '在 daemon 主机上创建 Git Worktree 失败'],
}

export function worktreeAddErrorMessage(e: unknown): string {
  const known = isMoguError(e) ? reasons[e.reason ?? ''] : undefined
  if (known) return t(known[0], known[1])
  if (errorCode(e) === Codes.Unknown) {
    return t('Connection interrupted while creating the worktree; check the worktree list before retrying', '创建 Worktree 时连接中断，它可能已创建成功，请先查看 Worktree 列表再重试')
  }
  return t('Could not create worktree: ', '无法创建 Worktree：') + errorMessage(e)
}
