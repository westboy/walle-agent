import { defineStore } from 'pinia'
import { ref } from 'vue'
import { Dialogs, ProjectService, type ConversationDTO, type ProjectDTO } from '@/api'

export const useProjectStore = defineStore('project', () => {
  const projects = ref<ProjectDTO[]>([])
  const loading = ref(false)
  const expanded = ref<Set<string>>(new Set())
  let loadSequence = 0

  async function load(includeClosed = false): Promise<void> {
    const sequence = ++loadSequence
    loading.value = true
    try {
      const rows = await ProjectService.ListProjects(includeClosed)
      if (sequence === loadSequence) projects.value = rows
    } finally {
      if (sequence === loadSequence) loading.value = false
    }
  }

  function upsert(project: ProjectDTO): void {
    const index = projects.value.findIndex((item) => item.id === project.id)
    if (index < 0) projects.value.unshift(project)
    else projects.value[index] = project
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
      Message: '选择当前会话使用的本地目录',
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
    if (project) project.name = name
  }

  async function close(projectID: string): Promise<void> {
    await ProjectService.CloseProject(projectID)
    projects.value = projects.value.filter((item) => item.id !== projectID)
  }

  function toggle(projectID: string): void {
    if (expanded.value.has(projectID)) expanded.value.delete(projectID)
    else expanded.value.add(projectID)
  }

  return { projects, loading, expanded, load, upsert, open, chooseAndOpen, createConversation, bindConversation, chooseAndBind, rename, close, toggle }
})
