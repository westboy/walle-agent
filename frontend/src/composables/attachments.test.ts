import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ChatService, type AttachmentInfo } from '@/api'
import { acceptAttachments, attachmentBlocked, attachmentIssue, attachmentKindLabel, stageFile, receiveFiles, reuseAttachment, type DraftAttachment } from './attachments'
import * as attachmentUtils from './attachments'
import { accountModels, draftModel, importModels } from './modelCatalog'
import { messageDisplayText } from './dialogueLabels'

const stage = vi.hoisted(() => vi.fn())
vi.mock('@/api', () => ({ ChatService: { StageAttachment: stage, DiscardAttachment: vi.fn() } }))
const image: AttachmentInfo = { id: 'file', name: '图.png', width: 640, height: 480, mediaType: 'image/png', size: 128, delivery: 'inline' }
const draft: DraftAttachment = { key: 1, name: image.name, size: image.size, info: image }

beforeEach(() => stage.mockReset())

describe('对话附件', () => {
  it('粘贴与拖入接收文件副本，普通文字粘贴由编辑器处理', () => {
    const file = new File(['sample'], 'screen.png', { type: 'image/png' })
    const add = vi.fn()
    const preventDefault = vi.fn()
    receiveFiles({ clipboardData: { files: [] }, preventDefault }, add)
    expect(preventDefault).not.toHaveBeenCalled()
    receiveFiles({ clipboardData: { files: [file] }, preventDefault }, add)
    receiveFiles({ dataTransfer: { files: [file] }, preventDefault }, add)
    expect(add.mock.calls).toEqual([[[file]], [[file]]])
    expect(preventDefault).toHaveBeenCalledTimes(2)
  })
  it('数量和总大小超限时不读取文件', async () => {
    const read = vi.fn()
    const full = Array.from({ length: 20 }, () => draft)
    await expect(stageFile(full, 'c', image, read)).rejects.toThrow('20 个')
    const large = { ...draft, size: 8 * 1048576 }
    await expect(stageFile([large, large], 'c', large, read)).rejects.toThrow('20 MiB')
    expect(read).not.toHaveBeenCalled()
  })
  it('允许添加第 20 个附件，第 21 个在读取前拒绝', async () => {
    stage.mockResolvedValueOnce(image)
    const read = vi.fn(async () => 'encoded')
    const list = Array.from({ length: 19 }, (_, index) => ({
      ...draft,
      key: index + 1,
      info: { ...image, id: `file-${index}` },
    }))

    await stageFile(list, 'c', { name: 'twentieth.txt', size: 1 }, read)
    expect(list).toHaveLength(20)
    expect(stage).toHaveBeenCalledWith('c', 'twentieth.txt', 'encoded')

    read.mockClear()
    await expect(stageFile(list, 'c', { name: 'extra.txt', size: 1 }, read)).rejects.toThrow('20 个')
    expect(read).not.toHaveBeenCalled()
    expect(list).toHaveLength(20)
  })
  it('历史附件同样允许第 20 个并拒绝第 21 个', () => {
    const list = Array.from({ length: 19 }, (_, index) => ({
      ...draft,
      key: index + 1,
      info: { ...image, id: `file-${index}` },
    }))
    expect(() => reuseAttachment(list, { ...image, id: 'file-19' })).not.toThrow()
    expect(list).toHaveLength(20)
    expect(() => reuseAttachment(list, { ...image, id: 'file-20' })).toThrow('20 个')
    expect(list).toHaveLength(20)
  })
  it('已就绪附件在普通对话（含完全访问）可发，特殊模式仍保留草稿', () => {
    expect(attachmentIssue([draft], 'supported', true)).toBe('')
    expect(attachmentIssue([draft], 'unknown', true)).toContain('未确认')
    expect(attachmentIssue([draft], 'unsupported', true)).toContain('不支持图片')
    expect(attachmentIssue([draft], 'supported', false)).toContain('普通对话')
    expect(attachmentIssue([{ ...draft, info: undefined }], 'supported', true)).toContain('处理')
    expect(attachmentIssue([{...draft,info:{...image,width:0,mediaType:'text/plain'}}], 'unsupported', true)).toBe('')
  })
  it('单个附件错误只在文件卡上说明，不再重复生成整轮提示，但仍阻止发送', () => {
    const broken: DraftAttachment = { key: 9, name: '血战_正文.md', size: 200000, error: '文本附件不能超过 128 KiB' }
    expect(attachmentIssue([broken], 'supported', true)).toBe('')
    expect(attachmentIssue([broken], 'supported', true)).not.toContain('处理')
    expect(attachmentBlocked([broken])).toBe(true)
    expect(attachmentBlocked([draft])).toBe(false)
  })
  it('不再限制文件选择后缀，工作区交付附件要求绑定工作区且不受图片能力限制', () => {
    expect(acceptAttachments).toBe('')
    const pdf: AttachmentInfo = { id: 'pdf', name: '简历.pdf', width: 0, height: 0, mediaType: 'application/pdf', size: 2048, delivery: 'workspace' }
    const docx: AttachmentInfo = { id: 'docx', name: '简历.docx', width: 0, height: 0, mediaType: 'text/plain', size: 900, delivery: 'inline' }
    const pdfDraft: DraftAttachment = { key: 2, name: pdf.name, size: pdf.size, info: pdf }
    const docxDraft: DraftAttachment = { key: 3, name: docx.name, size: docx.size, info: docx }

    expect(attachmentIssue([pdfDraft], 'unsupported', true, false)).toContain('绑定会话工作区')
    expect(attachmentIssue([pdfDraft], 'unsupported', true, true)).toBe('')
    expect(attachmentIssue([pdfDraft], 'supported', false, true)).toContain('普通对话')
    expect(attachmentIssue([docxDraft], 'unknown', true, false)).toBe('')
    expect(attachmentKindLabel(pdf)).toBe('文件 · 存工作区')
    expect(attachmentKindLabel(docx)).toBe('文档')
    expect(attachmentKindLabel(image)).toBe('图片')
  })
  it('历史附件再次引用只加入 ID 草稿，不读取或暂存字节', () => {
    const list: DraftAttachment[] = []
    const item = reuseAttachment(list, image)
    expect(item).toMatchObject({ info: image, historical: true })
    expect(list).toEqual([item])
    expect(stage).not.toHaveBeenCalled()
    expect(() => reuseAttachment(list, image)).toThrow('已在草稿中')
  })
  it('读取期间移除时丢弃迟到的附件，保持原会话归属', async () => {
    const pending = Promise.withResolvers<AttachmentInfo>()
    stage.mockReturnValueOnce(pending.promise)
    const list: DraftAttachment[] = []
    const staging = stageFile(list,'original',image,async ()=>'encoded')
    await Promise.resolve()
    expect(list).toHaveLength(1)
    list.splice(0, 1)
    pending.resolve(image)
    await staging
    expect(list).toHaveLength(0)
    expect(ChatService.DiscardAttachment).toHaveBeenCalledWith('original',image.id)
  })
  it('目录更新不抹掉手动选择，按账号使用服务端的能力判断', () => {
    const m = {id:'a',name:'A',contextWindow:1000,capabilities:[],imageOverride:'deny'}
    expect(importModels([draftModel(m)],[{...m,imageOverride:'',inputModalities:['text','image']}])[0].imageOverride).toBe('deny')
    const account={id:'p',type:'openai-compatible',enabled:true,baseUrl:'',name:'P',models:[m],hasKey:true,isLocal:false}
    const rows=accountModels([{...account,imageSupport:{a:'unsupported'}},{...account,id:'q',imageSupport:{a:'supported'}}])
    expect(rows.map(m=>m.imageSupport)).toEqual(['unsupported','supported'])
  })
  it('只有附件时导航显示简要描述', () => {
    expect(messageDisplayText({id:'u',role:'user',status:'done',createdAt:'',runId:'',parts:[],attachments:[image]})).toContain('图片')
  })
})

describe('长文本粘贴', () => {
  it('统计行数和字符数，发送时保留长文本与补充问题', () => {
    expect(attachmentUtils.pastedTextStats).toBeTypeOf('function')
    expect(attachmentUtils.pastedTextStats('a\n🙂')).toEqual({ lines: 2, chars: 3 })
    expect(attachmentUtils.pastedMessageContent).toBeTypeOf('function')
    expect(attachmentUtils.pastedMessageContent([{ id: 1, text: '长文本' }], '分析这个问题')).toBe('长文本\n\n分析这个问题')
  })

  it('只折叠长文本，短文本仍由编辑器处理', () => {
    const addFiles = vi.fn()
    const addText = vi.fn()
    const shortEvent = { clipboardData: { files: [], getData: () => '普通短文本' }, preventDefault: vi.fn() }
    receiveFiles(shortEvent, addFiles, addText)
    expect(shortEvent.preventDefault).not.toHaveBeenCalled()
    expect(addText).not.toHaveBeenCalled()

    const longText = Array.from({ length: 12 }, () => '一行').join('\n')
    const longEvent = { clipboardData: { files: [], getData: () => longText }, preventDefault: vi.fn() }
    receiveFiles(longEvent, addFiles, addText)
    expect(longEvent.preventDefault).toHaveBeenCalledOnce()
    expect(addText).toHaveBeenCalledWith(longText)
  })
})
