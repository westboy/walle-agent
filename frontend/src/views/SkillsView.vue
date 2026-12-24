/* SkillsView：技能设置节（设置弹窗内嵌）。
 * 按作用域（内置/用户级/项目级）分组展示、启停、导入标准 Claude 技能包、删除用户/项目技能与全文预览；
 * 原分区标签（内置/用户级/项目级）已由设置弹窗左侧分类导航承担，
 * 三组技能列表直接平铺进 settings-section-body（保留分组结构，去掉分区标签行）。
 * 视觉遵循设计系统：.settings-section 骨架 + .list-row 轻量行 + EmptyState 空态；
 * 紫色等颜色一律经令牌取用，双主题成立。 */
<template>
  <section class="settings-section">
    <header class="settings-section-head">
      <div class="section-head-text">
        <h2 class="settings-section-title">技能</h2>
        <p class="settings-section-desc">技能告诉 walle 如何完成特定任务。同名时优先使用项目技能，其次是个人技能和内置技能。</p>
      </div>
      <n-button size="small" quaternary :loading="importing" @click="pickImport">
        <template #icon><Icon name="plus" /></template>
        导入技能
      </n-button>
      <input ref="importInput" type="file" hidden accept=".zip,.md,.markdown" aria-label="导入技能" @change="onImportFile" />
    </header>
    <div class="settings-section-body">
      <div v-for="g in groups" :key="g.key" class="list-rows">
        <div v-for="s in g.items" :key="s.name" class="list-row">
          <div class="list-row-main">
            <div class="skill-head">
              <span class="list-row-title skill-name">{{ s.name }}</span>
              <n-tag size="small" :bordered="false" :type="scopeType(s.scope)">{{ scopeLabel(s.scope) }}</n-tag>
              <n-tag v-if="s.resources?.length" size="tiny" :bordered="false">含 {{ s.resources.length }} 个资源文件</n-tag>
            </div>
            <p class="list-row-sub skill-desc">{{ s.description }}</p>
            <div v-if="s.triggers.length" class="skill-triggers">
              <n-tag v-for="t in s.triggers" :key="t" size="tiny" :bordered="false">{{ t }}</n-tag>
            </div>
            <p class="skill-path" :title="s.path">{{ s.path }}</p>
          </div>
          <div class="list-row-actions">
            <n-button size="tiny" quaternary @click="preview(s)">查看全文</n-button>
            <n-button v-if="s.scope !== 'builtin'" size="tiny" quaternary type="error" @click="askDelete(s)">删除</n-button>
            <n-switch :value="s.enabled" size="small" @update:value="(v) => toggle(s, v)" />
          </div>
        </div>
      </div>

      <EmptyState v-if="!skills.length" icon="zap" title="暂无技能">
        <p>
          点击「导入技能」导入 .zip 技能包或 SKILL.md，也可以在
          <code>~/.walle/skills/&lt;name&gt;/SKILL.md</code> 或
          <code>&lt;workspace&gt;/.agent/skills/&lt;name&gt;/SKILL.md</code> 创建。
        </p>
      </EmptyState>
    </div>

    <n-modal v-model:show="showPreview" preset="card" style="width: 640px" :title="`技能：${previewName}`">
      <pre class="preview-content">{{ previewContent }}</pre>
    </n-modal>

    <n-modal v-model:show="showDeleteModal" preset="card" class="confirm-modal" style="width: 420px" title="删除技能">
      <p class="confirm-copy">确定删除「{{ pendingDelete?.name }}」吗？技能目录及其中资源文件会一并删除，此操作无法撤销。</p>
      <template #footer>
        <div class="modal-actions">
          <n-button @click="showDeleteModal = false">取消</n-button>
          <n-button type="error" :loading="deleting" @click="confirmDelete">删除技能</n-button>
        </div>
      </template>
    </n-modal>
  </section>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useMessage } from 'naive-ui'
import { SkillService, type SkillDTO } from '@/api'
import EmptyState from '@/components/EmptyState.vue'
import Icon from '@/components/Icon.vue'

const MAX_IMPORT_BYTES = 8 * 1024 * 1024
const message = useMessage()
const skills = ref<SkillDTO[]>([])
const showPreview = ref(false)
const previewName = ref('')
const previewContent = ref('')
const importInput = ref<HTMLInputElement | null>(null)
const importing = ref(false)
const showDeleteModal = ref(false)
const pendingDelete = ref<SkillDTO | null>(null)
const deleting = ref(false)

async function load() {
  skills.value = await SkillService.ListSkills()
}

async function toggle(s: SkillDTO, enabled: boolean) {
  await SkillService.SetEnabled(s.name, enabled)
  await load()
}

async function preview(s: SkillDTO) {
  const full = await SkillService.GetSkill(s.name)
  previewName.value = s.name
  previewContent.value = full?.content ?? ''
  showPreview.value = true
}

function pickImport() {
  importInput.value?.click()
}

function errorText(err: unknown) {
  return err instanceof Error ? err.message : String(err)
}

function readBase64(file: File) {
  return new Promise<string>((resolve, reject) => {
    const reader = new FileReader()
    reader.onerror = () => reject(new Error('读取技能文件失败'))
    reader.onload = () => {
      const result = String(reader.result ?? '')
      const comma = result.indexOf(',')
      if (!result.startsWith('data:') || comma < 0) {
        reject(new Error('读取技能文件失败'))
        return
      }
      resolve(result.slice(comma + 1))
    }
    reader.readAsDataURL(file)
  })
}

async function onImportFile(event: Event) {
  const input = event.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  if (!file) return
  if (file.size > MAX_IMPORT_BYTES) {
    message.error('技能包不能超过 8 MiB')
    return
  }
  importing.value = true
  try {
    const encoded = await readBase64(file)
    const imported = await SkillService.ImportSkill(file.name, encoded)
    await load()
    message.success(`已导入技能「${imported?.name ?? file.name}」`)
  } catch (err) {
    message.error(`导入失败：${errorText(err)}`)
  } finally {
    importing.value = false
  }
}

function askDelete(s: SkillDTO) {
  pendingDelete.value = s
  showDeleteModal.value = true
}

async function confirmDelete() {
  if (!pendingDelete.value) return
  deleting.value = true
  try {
    const name = pendingDelete.value.name
    await SkillService.DeleteSkill(name)
    showDeleteModal.value = false
    pendingDelete.value = null
    await load()
    message.success(`已删除技能「${name}」`)
  } catch (err) {
    message.error(`删除失败：${errorText(err)}`)
  } finally {
    deleting.value = false
  }
}

function scopeType(scope: string) {
  return scope === 'builtin' ? 'info' : scope === 'project' ? 'success' : 'default'
}
function scopeLabel(scope: string) {
  return scope === 'builtin' ? '内置' : scope === 'project' ? '项目级' : '用户级'
}

// 按作用域分区：项目级 > 用户级 > 内置；空分区不占位（与侧栏日期分组一致），
// 用户级兜底口径与 scopeLabel 相同，避免未知 scope 丢失展示
const groups = computed(() => {
  const pick = (match: (scope: string) => boolean) => skills.value.filter((s) => match(s.scope))
  const all = [
    { key: 'builtin', label: '内置', icon: 'package', hint: '随 walle 发布', items: pick((sc) => sc === 'builtin') },
    { key: 'user', label: '用户级', icon: 'key', hint: '~/.walle/skills/，覆盖内置', items: pick((sc) => sc !== 'builtin' && sc !== 'project') },
    { key: 'project', label: '项目级', icon: 'git', hint: '工作区 .agent/skills/，覆盖用户级', items: pick((sc) => sc === 'project') },
  ]
  return all.filter((g) => g.items.length > 0)
})

onMounted(load)
</script>

<style scoped>
/* 弹窗内标题行：标题文案在左，导入按钮在右（与插件设置节一致） */
.settings-section-head { flex-direction: row; align-items: flex-start; justify-content: space-between; gap: var(--w-space-4); }
.section-head-text { display: flex; flex-direction: column; gap: 2px; min-width: 0; }
.skill-head { display: flex; align-items: center; flex-wrap: wrap; gap: var(--w-space-2); min-width: 0; }
.skill-name { font-family: var(--w-font-mono); font-weight: 600; }
.skill-desc { color: var(--w-color-text-2); }
.skill-triggers { display: flex; flex-wrap: wrap; gap: var(--w-space-1); margin-top: var(--w-space-1); }
.skill-path {
  margin-top: var(--w-space-1);
  color: var(--w-color-text-3);
  font-size: var(--w-font-size-sm);
  font-family: var(--w-font-mono);
  overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}
.preview-content {
  font-family: var(--w-font-mono); font-size: var(--w-font-size-sm);
  white-space: pre-wrap; word-break: break-word;
  background: var(--w-color-surface-2);
  padding: var(--w-space-3); border-radius: var(--w-radius-sm);
  max-height: 480px; overflow: auto;
}
.confirm-copy { color: var(--w-color-text-2); line-height: var(--w-line-height); }
.modal-actions { display: flex; justify-content: flex-end; gap: var(--w-space-2); }
</style>
