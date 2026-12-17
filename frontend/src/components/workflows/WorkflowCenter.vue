<script setup lang="ts">
import '../../styles/views/workflows.css'
import {
  ArrowLeft,
  Braces,
  Database,
  Download,
  Play,
  Plus,
  Save,
  Search,
  ShieldAlert,
  Trash2,
  Upload,
  Workflow,
  X,
} from '@lucide/vue'
import { computed, onMounted } from 'vue'
import FancunButton from '../ui/FancunButton.vue'
import { useAppShellStore } from '../../stores/appShell'
import { useWorkflowsStore } from '../../stores/workflows'

const timeFormatter = new Intl.DateTimeFormat('zh-CN', {
  month: '2-digit',
  day: '2-digit',
  hour: '2-digit',
  minute: '2-digit',
})

const appShell = useAppShellStore()
const workflows = useWorkflowsStore()

const selected = computed(() => workflows.selectedWorkflow)

onMounted(() => {
  void workflows.load()
})

function formatTime(seconds?: number) {
  if (!seconds) return '未保存'
  return timeFormatter.format(new Date(seconds * 1000))
}
</script>

<template>
  <main class="min-h-screen bg-[var(--background)] text-[var(--foreground)]">
    <div class="app-frame">
      <section class="launcher-shell workflow-shell" aria-label="工作流宏中心">
        <header class="tool-header">
          <div class="brand-mark" aria-hidden="true">
            <Workflow :size="18" />
          </div>
          <div class="brand-copy">
            <span>工作流宏</span>
            <small>命令链 · 变量传递 · 执行反馈</small>
          </div>
          <div class="header-tools">
            <span class="system-pill" :class="workflows.status?.legacyImported ? 'is-on' : ''">
              <Database :size="13" />
              {{ workflows.status?.legacyImported ? '已导入旧配置' : '本地配置' }}
            </span>
            <span class="system-pill">
              <Workflow :size="13" />
              {{ workflows.status?.count ?? workflows.workflows.length }} 个
            </span>
            <FancunButton size="sm" variant="secondary" @click="appShell.openLauncher()">
              <ArrowLeft :size="14" />
              启动器
            </FancunButton>
          </div>
        </header>

        <div class="tool-toolbar workflow-toolbar">
          <FancunButton size="sm" variant="primary" :disabled="workflows.isSaving" @click="workflows.createWorkflow()">
            <Plus :size="14" />
            新建工作流
          </FancunButton>
          <FancunButton size="sm" variant="secondary" :disabled="!workflows.draft || workflows.isSaving" @click="workflows.saveDraft()">
            <Save :size="14" />
            {{ workflows.isSaving ? '保存中...' : workflows.draftModified ? '保存修改' : '保存工作流' }}
          </FancunButton>
          <FancunButton
            size="sm"
            variant="secondary"
            :class="{ 'is-armed-danger': Boolean(selected && workflows.deleteArmedId === selected.id) }"
            :disabled="!selected || workflows.isSaving"
            @click="workflows.deleteWorkflow(selected)"
          >
            <Trash2 :size="14" />
            {{ selected && workflows.deleteArmedId === selected.id ? '确认删除' : '删除工作流' }}
          </FancunButton>
          <FancunButton size="sm" variant="secondary" @click="workflows.exportData()">
            <Download :size="14" />
            导出
          </FancunButton>
          <div class="hosts-toolbar-spacer" />
          <div class="tool-search workflow-run-input">
            <Search :size="17" />
            <input
              v-model="workflows.runInput"
              spellcheck="false"
              placeholder="可选输入，步骤中用 {input} 引用..."
            />
          </div>
          <FancunButton
            size="sm"
            variant="primary"
            :class="{ 'is-armed-danger': Boolean(selected && workflows.riskArmedId === selected.id) }"
            :disabled="!selected || workflows.isRunning || workflows.isSaving"
            @click="workflows.runSelected(selected)"
          >
            <Play :size="14" />
            {{ workflows.isRunning ? '运行中...' : selected && workflows.riskArmedId === selected.id ? '确认运行' : '运行' }}
          </FancunButton>
        </div>

        <div class="workflow-workspace">
          <section class="workflow-list" aria-label="工作流列表">
            <div v-if="workflows.isLoading && !workflows.workflows.length" class="tool-loading-state">
              <Workflow :size="22" />
              <strong>正在加载工作流...</strong>
              <small>读取本地工作流配置</small>
            </div>

            <div v-else-if="workflows.loadError && !workflows.workflows.length" class="tool-error-state">
              <Workflow :size="22" />
              <strong>工作流加载失败</strong>
              <small>{{ workflows.loadError }}</small>
              <FancunButton size="sm" variant="secondary" @click="workflows.load()">重试加载</FancunButton>
            </div>

            <template v-else-if="workflows.workflows.length">
              <button
                v-for="workflow in workflows.workflows"
                :key="workflow.id"
                class="workflow-row"
                :class="{ 'is-selected': workflow.id === workflows.selectedId }"
                @click="workflows.select(workflow.id)"
              >
                <span class="workflow-row-icon">
                  <Workflow :size="15" />
                </span>
                <span class="workflow-row-main">
                  <span class="workflow-row-title">{{ workflow.name }}</span>
                  <span class="workflow-row-meta">{{ workflow.id }} · {{ workflow.steps.length }} 步 · {{ formatTime(workflow.updatedAt) }}</span>
                </span>
              </button>
            </template>

            <div v-else class="tool-empty-state">
              <Workflow :size="22" />
              <strong>还没有工作流</strong>
              <small>点击左上角“新建工作流”开始创建</small>
            </div>
          </section>

          <section class="workflow-editor" aria-label="工作流编辑">
            <template v-if="workflows.draft">
              <div class="workflow-editor-grid">
                <label>
                  <span>ID</span>
                  <input
                    :value="workflows.draft.id"
                    class="settings-input"
                    spellcheck="false"
                    placeholder="clip-md5"
                    @input="workflows.updateDraft({ id: ($event.target as HTMLInputElement).value })"
                  />
                </label>
                <label>
                  <span>名称</span>
                  <input
                    :value="workflows.draft.name"
                    class="settings-input"
                    spellcheck="false"
                    placeholder="剪贴板文本 -> MD5"
                    @input="workflows.updateDraft({ name: ($event.target as HTMLInputElement).value })"
                  />
                </label>
              </div>

              <label class="workflow-description">
                <span>说明</span>
                <input
                  :value="workflows.draft.description"
                  class="settings-input"
                  spellcheck="false"
                  placeholder="描述这个命令链的用途"
                  @input="workflows.updateDraft({ description: ($event.target as HTMLInputElement).value })"
                />
              </label>

              <div class="workflow-step-header">
                <div>
                  <span class="preview-kicker">步骤</span>
                  <h2>命令链步骤</h2>
                </div>
                <FancunButton size="sm" variant="secondary" @click="workflows.addStep()">
                  <Plus :size="14" />
                  添加步骤
                </FancunButton>
              </div>

              <div class="workflow-steps">
                <div v-for="(step, index) in workflows.draft.steps" :key="index" class="workflow-step">
                  <span class="workflow-step-index">{{ index + 1 }}</span>
                  <label>
                    <span>命令</span>
                    <input
                      :value="step.command"
                      class="settings-input"
                      spellcheck="false"
                      placeholder="hash {clipboard}"
                      @input="workflows.updateStep(index, { command: ($event.target as HTMLInputElement).value })"
                    />
                  </label>
                  <label>
                    <span>选择结果</span>
                    <input
                      :value="step.pick"
                      class="settings-input"
                      spellcheck="false"
                      placeholder="MD5 / 编码结果"
                      @input="workflows.updateStep(index, { pick: ($event.target as HTMLInputElement).value })"
                    />
                  </label>
                  <button class="icon-button" type="button" @click="workflows.removeStep(index)">
                    <X :size="15" />
                  </button>
                </div>
              </div>
            </template>

            <div v-else-if="workflows.isLoading" class="tool-loading-state">
              <Workflow :size="22" />
              <strong>正在载入工作流...</strong>
            </div>

            <div v-else-if="workflows.loadError" class="tool-error-state">
              <Workflow :size="22" />
              <strong>无法载入工作流</strong>
              <small>{{ workflows.loadError }}</small>
              <FancunButton size="sm" variant="secondary" @click="workflows.load()">重试加载</FancunButton>
            </div>

            <div v-else class="tool-empty-state">
              <Workflow :size="22" />
              <strong>选择一个工作流进行编辑</strong>
            </div>
          </section>

          <aside class="workflow-run-panel" aria-label="工作流运行结果">
            <div class="side-panel">
              <Braces :size="16" />
              <strong>变量</strong>
              <small>{clipboard} 当前剪贴板 · {input} 本次输入 · {prev} 上一步输出</small>
            </div>

            <div class="side-panel">
              <Database :size="16" />
              <strong>{{ workflows.status?.path || '%APPDATA%/Fancun/fancun.sqlite' }}</strong>
              <small>旧配置：{{ workflows.status?.legacyPath || '%APPDATA%/x-tools/config.json' }}</small>
            </div>

            <div class="side-panel workflow-data-panel">
              <div class="side-title">
                <Download :size="15" />
                导入导出
              </div>
              <p>导出会写入 Fancun exports 目录，并把 JSON 复制到剪贴板；导入只接受 Fancun 工作流 JSON。</p>
              <small v-if="workflows.exportResult?.path">{{ workflows.exportResult.path }}</small>
              <textarea
                v-model="workflows.importText"
                class="workflow-import-textarea"
                spellcheck="false"
                placeholder="粘贴导出的 workflows JSON..."
              />
              <div class="workflow-side-actions">
                <FancunButton size="sm" variant="secondary" @click="workflows.exportData()">
                  <Download :size="14" />
                  导出
                </FancunButton>
                <FancunButton size="sm" variant="secondary" :disabled="workflows.isSaving" @click="workflows.importData()">
                  <Upload :size="14" />
                  导入
                </FancunButton>
              </div>
              <small v-if="workflows.importResult">{{ workflows.importResult.message }}</small>
            </div>

            <template v-if="workflows.lastRun">
              <div class="workflow-run-summary" :class="{ 'is-ok': workflows.lastRun.ok }">
                <span>{{ workflows.lastRun.requiresConfirmation ? '待确认' : workflows.lastRun.ok ? '完成' : '失败' }}</span>
                <strong>{{ workflows.lastRun.message }}</strong>
              </div>
              <div v-if="workflows.lastRun.requiresConfirmation" class="workflow-risk-panel">
                <div class="side-title">
                  <ShieldAlert :size="15" />
                  高风险确认
                </div>
                <small v-for="reason in workflows.lastRun.riskReasons" :key="reason">{{ reason }}</small>
              </div>
              <div class="workflow-run-steps">
                <div v-for="step in workflows.lastRun.steps" :key="step.index" class="workflow-run-step" :class="{ 'is-ok': step.ok }">
                  <span>{{ step.index }}</span>
                  <div>
                    <strong>{{ step.renderedCommand || step.command }}</strong>
                    <small>{{ step.ok ? step.pickedTitle : step.message }}</small>
                    <code v-if="step.output">{{ step.output }}</code>
                  </div>
                </div>
              </div>
            </template>

            <pre v-else class="hosts-diff">运行后会显示每一步渲染后的命令、命中结果和最终复制内容。</pre>
          </aside>
        </div>

        <footer class="status-strip">
          <span>
            <Workflow :size="14" />
            工作流动作由结果显式声明
          </span>
          <span>
            <Braces :size="14" />
            不允许递归调用工作流
          </span>
          <span
            v-if="workflows.feedback"
            class="inline-feedback"
            :class="{ 'is-danger': workflows.feedbackTone === 'danger' }"
          >{{ workflows.feedback }}</span>
        </footer>
      </section>
    </div>
  </main>
</template>
