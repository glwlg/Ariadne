<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { Download, GitBranch, RefreshCw, Upload, X } from '@lucide/vue'
import FancunButton from '../ui/FancunButton.vue'
import { useAPITestingStore } from '../../stores/apiTesting'

const props = defineProps<{
  open: boolean
}>()

const emit = defineEmits<{
  close: []
}>()

const apiTesting = useAPITestingStore()
const repoPathInputRef = ref<HTMLInputElement | null>(null)
const repoPath = ref('')
const remote = ref('')
const message = ref('')
let previousFocus: HTMLElement | null = null

function onWindowKeydown(event: KeyboardEvent) {
  if (event.isComposing || event.keyCode === 229) return
  if (event.key === 'Escape') {
    event.preventDefault()
    event.stopPropagation()
    emit('close')
  }
}

const statusText = computed(() => {
  const status = apiTesting.gitStatus
  if (!status) return apiTesting.draftCollection?.git?.path ? '未读取状态' : '未绑定'
  return status.error || status.message
})
const isBound = computed(() => Boolean(apiTesting.draftCollection?.git?.path))

watch(
  () => props.open,
  (open) => {
    if (open) {
      previousFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null
      repoPath.value = apiTesting.draftCollection?.git?.path || ''
      remote.value = apiTesting.draftCollection?.git?.remote || ''
      message.value = `更新 ${apiTesting.draftCollection?.name || 'API 集合'}`
      if (repoPath.value) void apiTesting.refreshGitStatus()
      window.addEventListener('keydown', onWindowKeydown, true)
      void nextTick(() => repoPathInputRef.value?.focus())
    } else {
      window.removeEventListener('keydown', onWindowKeydown, true)
      previousFocus?.focus()
      previousFocus = null
    }
  },
  { immediate: true },
)

onBeforeUnmount(() => {
  window.removeEventListener('keydown', onWindowKeydown, true)
  previousFocus?.focus()
  previousFocus = null
})

function configure() {
  void apiTesting.configureGit(repoPath.value, remote.value)
}

function refresh() {
  void apiTesting.refreshGitStatus()
}

function pull() {
  void apiTesting.pullGit()
}

function commitPush() {
  void apiTesting.commitPushGit(message.value)
}
</script>

<template>
  <div v-if="open" class="api-modal-layer" role="dialog" aria-modal="true" aria-label="Git 同步">
    <div class="api-modal-backdrop" @click="emit('close')" />
    <section class="api-git-panel">
      <header>
        <div>
          <GitBranch :size="16" />
          <strong>Git 同步</strong>
        </div>
        <button type="button" aria-label="关闭" @click="emit('close')">
          <X :size="16" />
        </button>
      </header>

      <div class="api-git-body">
        <label class="api-field">
          <span>Git 目录</span>
          <input ref="repoPathInputRef" v-model="repoPath" class="api-input" placeholder="D:\api\opscore" />
        </label>
        <label class="api-field">
          <span>远端地址</span>
          <input v-model="remote" class="api-input" placeholder="https://example.com/team/opscore-api.git" />
        </label>
        <div class="api-git-actions">
          <FancunButton v-if="isBound" size="sm" variant="secondary" :disabled="apiTesting.isGitSyncing || !repoPath.trim()" @click="configure">
            更新绑定
          </FancunButton>
          <FancunButton size="sm" variant="secondary" :disabled="apiTesting.isGitSyncing || !apiTesting.draftCollection?.git?.path" @click="refresh">
            <RefreshCw :size="14" />
            状态
          </FancunButton>
          <FancunButton size="sm" variant="secondary" :disabled="apiTesting.isGitSyncing || !apiTesting.draftCollection?.git?.path" @click="pull">
            <Download :size="14" />
            拉取
          </FancunButton>
        </div>

        <section class="api-git-status" :class="{ 'is-danger': apiTesting.gitStatus && !apiTesting.gitStatus.ok }">
          <div>
            <span>{{ statusText }}</span>
            <small v-if="apiTesting.gitStatus?.branch">{{ apiTesting.gitStatus.branch }}</small>
          </div>
          <div v-if="apiTesting.gitStatus?.path" class="api-git-path">{{ apiTesting.gitStatus.path }}</div>
          <div v-if="apiTesting.gitStatus?.files?.length" class="api-git-files">
            <span v-for="file in apiTesting.gitStatus.files.slice(0, 6)" :key="file">{{ file }}</span>
          </div>
        </section>

        <label class="api-field">
          <span>提交信息</span>
          <input v-model="message" class="api-input" placeholder="更新 API 集合" />
        </label>
      </div>

      <footer>
        <FancunButton size="sm" variant="ghost" @click="emit('close')">关闭</FancunButton>
        <FancunButton v-if="!isBound" size="sm" variant="primary" :disabled="apiTesting.isGitSyncing || !repoPath.trim()" @click="configure">
          <GitBranch :size="14" />
          绑定
        </FancunButton>
        <FancunButton v-else size="sm" variant="primary" :disabled="apiTesting.isGitSyncing" @click="commitPush">
          <Upload :size="14" />
          提交并推送
        </FancunButton>
      </footer>
    </section>
  </div>
</template>
