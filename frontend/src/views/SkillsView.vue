/* SkillsView：技能设置节（设置弹窗内嵌）。
 * 按作用域（内置/用户级/项目级）分组展示、启停、全文预览；
 * 原分区标签（内置/用户级/项目级）已由设置弹窗左侧分类导航承担，
 * 三组技能列表直接平铺进 settings-section-body（保留分组结构，去掉分区标签行）。
 * 视觉遵循设计系统：.settings-section 骨架 + .list-row 轻量行 + EmptyState 空态；
 * 紫色等颜色一律经令牌取用，双主题成立。 */
<template>
  <section class="settings-section">
    <header class="settings-section-head">
      <h2 class="settings-section-title">技能</h2>
      <p class="settings-section-desc">技能告诉 walle 如何完成特定任务。同名时优先使用项目技能，其次是个人技能和内置技能。</p>
    </header>
    <div class="settings-section-body">
      <div v-for="g in groups" :key="g.key" class="list-rows">
        <div v-for="s in g.items" :key="s.name" class="list-row">
          <div class="list-row-main">
            <div class="skill-head">
              <span class="list-row-title skill-name">{{ s.name }}</span>
              <n-tag size="small" :bordered="false" :type="scopeType(s.scope)">{{ scopeLabel(s.scope) }}</n-tag>
            </div>
            <p class="list-row-sub skill-desc">{{ s.description }}</p>
            <div v-if="s.triggers.length" class="skill-triggers">
              <n-tag v-for="t in s.triggers" :key="t" size="tiny" :bordered="false">{{ t }}</n-tag>
            </div>
            <p class="skill-path" :title="s.path">{{ s.path }}</p>
          </div>
          <div class="list-row-actions">
            <n-button size="tiny" quaternary @click="preview(s)">查看全文</n-button>
            <n-switch :value="s.enabled" size="small" @update:value="(v) => toggle(s, v)" />
          </div>
        </div>
      </div>

      <EmptyState v-if="!skills.length" icon="zap" title="暂无技能">
        <p>
          在 <code>~/.walle/skills/&lt;name&gt;/SKILL.md</code> 或
          <code>&lt;workspace&gt;/.agent/skills/&lt;name&gt;/SKILL.md</code> 创建。
        </p>
      </EmptyState>
    </div>

    <n-modal v-model:show="showPreview" preset="card" style="width: 640px" :title="`技能：${previewName}`">
      <pre class="preview-content">{{ previewContent }}</pre>
    </n-modal>
  </section>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { SkillService, type SkillDTO } from '@/api'
import EmptyState from '@/components/EmptyState.vue'

const skills = ref<SkillDTO[]>([])
const showPreview = ref(false)
const previewName = ref('')
const previewContent = ref('')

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
.skill-head { display: flex; align-items: center; gap: var(--w-space-2); min-width: 0; }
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
</style>
