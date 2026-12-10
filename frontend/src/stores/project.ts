import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import { Dialogs, ProjectService, type ConversationDTO, type ProjectDTO } from '@/api'
import { mergeListChanges } from './conversationNavigation'

export const useProjectStore = defineStore('project', () => {
  const projects = ref<ProjectDTO[]>([])
  const loading = ref(false)
  const expanded = ref<Set<string>>(new Set())
  const openProjects = computed(() => projects.value.filter((project) => !project.closed))
  const allExpanded = computed(() => openProjects.value.length > 0
    && openProjects.value.every((project) => expanded.value.has(project.id)))
  let loaded = false
  let pending: {
    includeClosed: boolean
    changes: Map<string, ProjectDTO | null>
    promise: Promise<void>
  } | null = null

  function load(includeClosed = false): Promise<void> {
    if (pending?.includeClosed === includeClosed) return pending.promise
    const changes = new Map<string, ProjectDTO | null>()
    loading.value = true
    const promise = ProjectService.ListProjects(includeClosed)
      .then((rows) => {
        if (pending?.changes !== changes) return
        projects.value = mergeListChanges(rows, changes)
        loaded = true
      })
      .finally(() => {
        if (pending?.changes !== changes) return
        pending = null
        loading.value = false
      })
    pending = { includeClosed, changes, promise }
    return promise
  }

  async function ensureLoaded(): Promise<void> {
    while (!loaded) {
      await (pending?.promise ?? load())
    }
  }

  function upsert(project: ProjectDTO): void {
    const index = projects.value.findIndex((item) => item.id === project.id)
    if (index < 0) projects.value.unshift(project)
    else projects.value[index] = project
    pending?.changes.set(project.id, project)
  }

  async function open(path: string): Promise<ProjectDTO | null> {
    const project = await ProjectService.OpenProject(path)
    if (project) upsert(project)
    return project
  }

  async function chooseAndOpen(): Promise<ProjectDTO | null> {
    const path = await Dialogs.OpenFile({
      Title: '选择项目目录',
      Message: '选择要添加为项目的本地目录',
      CanChooseDirectories: true,
      CanChooseFiles: false,
      AllowsMultipleSelection: false,
    })
    if (!path) return null
    return open(path)
  }

  async function createConversation(projectID: string, modelRef: string, presetID = ''): Promise<ConversationDTO | null> {
    return ProjectService.CreateProjectConversation(projectID, modelRef, presetID)
  }

  async function bindConversation(conversationID: string, path: string): Promise<ConversationDTO | null> {
    return ProjectService.BindConversationWorkspace(conversationID, path)
  }

  async function chooseAndBind(conversationID: string): Promise<ConversationDTO | null> {
    const path = await Dialogs.OpenFile({
      Title: '选择工作目录',
      Message: '选择当前对话使用的本地目录',
      CanChooseDirectories: true,
      CanChooseFiles: false,
      AllowsMultipleSelection: false,
    })
    if (!path) return null
    return bindConversation(conversationID, path)
  }

  async function rename(projectID: string, name: string): Promise<void> {
    await ProjectService.RenameProject(projectID, name)
    const project = projects.value.find((item) => item.id === projectID)
    if (project) upsert({ ...project, name })
  }

  async function close(projectID: string): Promise<void> {
    await ProjectService.CloseProject(projectID)
    projects.value = projects.value.filter((item) => item.id !== projectID)
    pending?.changes.set(projectID, null)
  }

  function toggle(projectID: string): void {
    if (expanded.value.has(projectID)) expanded.value.delete(projectID)
    else expanded.value.add(projectID)
  }

  function toggleAll(): void {
    const collapse = allExpanded.value
    // 只改变当前可见项目，避免批量操作抹掉已关闭项目的独立展开状态。
    for (const project of openProjects.value) {
      if (collapse) expanded.value.delete(project.id)
      else expanded.value.add(project.id)
    }
  }

  return { projects, openProjects, loading, expanded, allExpanded, load, ensureLoaded, upsert, open, chooseAndOpen, createConversation, bindConversation, chooseAndBind, rename, close, toggle, toggleAll }
})
