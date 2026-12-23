package builtin

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"walle-agent/internal/tools"

	"golang.org/x/sys/windows"
)

const (
	// PROC_THREAD_ATTRIBUTE_JOB_LIST in the Windows SDK uses attribute number 13.
	processJobList = 0x0002000D
	jobStopTimeout = 4 * time.Second
)

var fullAccessShellProbe = newFullAccessShellProbeCache(probeWindowsFullAccessShell)

func probeWindowsFullAccessShell() error {
	ordinary, err := ordinaryWindowsToken()
	if err != nil {
		return newFullAccessShellFailure("token_inspection_failed", "无法确认当前 Windows 进程权限，请重试", true, err)
	}
	if !ordinary {
		return newFullAccessShellFailure("elevated_token", "请以普通用户权限启动 walle", false, nil)
	}
	job, err := newShellJob()
	if err != nil {
		return newFullAccessShellFailure("job_object_failed", "无法创建受管命令进程组，请重试", true, err)
	}
	defer windows.CloseHandle(job)
	null, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return newFullAccessShellFailure("shell_io_failed", "无法准备受管命令输入输出，请重试", true, err)
	}
	defer null.Close()
	proc, err := startSuspendedShell(job, os.TempDir(), "exit /b 0", null, null)
	if err != nil {
		return newFullAccessShellFailure("shell_start_failed", "无法启动受管命令进程，请重试", true, err)
	}
	defer windows.CloseHandle(proc.Process)
	defer windows.CloseHandle(proc.Thread)
	if err := stopShellJob(job); err != nil {
		return newFullAccessShellFailure("job_stop_failed", "无法确认受管命令进程组已停止，请重试", true, err)
	}
	return nil
}

// InspectFullAccessShell 检查普通用户令牌及命令进程能否在启动前加入可终止的 Job。
// 成功结果缓存于当前进程；失败结果不缓存，允许下次查询重新探测。
func InspectFullAccessShell() FullAccessShellStatus { return fullAccessShellProbe.inspect() }

// FullAccessShellAvailable 保留布尔判定入口，供执行边界快速复用。
func FullAccessShellAvailable() bool { return InspectFullAccessShell().Available }

func windowsShellProgram() (string, error) {
	systemDir, err := windows.GetSystemDirectory()
	if err != nil {
		return "", fmt.Errorf("定位系统命令解释器: %w", err)
	}
	return filepath.Join(systemDir, "cmd.exe"), nil
}

func windowsShellCommandLine(program, command string) string {
	// cmd.exe parses its own grammar. /s removes the outer pair of quotes
	// so quoted parts of the user-approved command reach /c verbatim.
	return `"` + program + `" /d /s /c "` + command + `"`
}

func newShellCommand(ctx context.Context, command string) (*exec.Cmd, error) {
	program, err := windowsShellProgram()
	if err != nil {
		return nil, err
	}
	cmd := tools.NewManagedCommand(ctx, program)
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: windowsShellCommandLine(program, command)}
	return cmd, nil
}

func ordinaryWindowsToken() (bool, error) {
	var elevated, size uint32
	err := windows.GetTokenInformation(windows.GetCurrentProcessToken(), windows.TokenElevation,
		(*byte)(unsafe.Pointer(&elevated)), uint32(unsafe.Sizeof(elevated)), &size)
	if err != nil {
		return false, fmt.Errorf("读取当前进程令牌: %w", err)
	}
	if size != uint32(unsafe.Sizeof(elevated)) {
		return false, errors.New("当前进程令牌信息长度异常")
	}
	return elevated == 0, nil
}

func runFullAccessShell(ctx context.Context, dir, command string) (string, uint32, error) {
	if !FullAccessShellAvailable() {
		return "", 0, errors.New("当前 Windows 进程无法安全启动可撤回的命令")
	}
	ordinary, err := ordinaryWindowsToken()
	if err != nil {
		return "", 0, fmt.Errorf("确认当前 Windows 进程权限: %w", err)
	}
	if !ordinary {
		return "", 0, errors.New("当前 Windows 进程无法安全启动可撤回的命令")
	}
	if strings.HasPrefix(filepath.VolumeName(dir), `\\`) {
		return "", 0, errors.New("系统命令解释器需要本地盘符工作目录，命令未启动")
	}
	if err := ctx.Err(); err != nil {
		return "", 0, err
	}

	job, err := newShellJob()
	if err != nil {
		return "", 0, err
	}
	defer func() {
		if job != 0 {
			windows.CloseHandle(job)
		}
	}()
	stdin, err := os.Open(os.DevNull)
	if err != nil {
		return "", 0, fmt.Errorf("打开命令输入: %w", err)
	}
	defer stdin.Close()
	reader, writer, err := os.Pipe()
	if err != nil {
		return "", 0, fmt.Errorf("建立命令输出管道: %w", err)
	}
	defer reader.Close()
	defer writer.Close()

	proc, err := startSuspendedShell(job, dir, command, stdin, writer)
	if err != nil {
		return "", 0, err
	}
	defer windows.CloseHandle(proc.Process)
	defer windows.CloseHandle(proc.Thread)
	_ = writer.Close()

	err = tools.WithFullAccessLaunch(ctx, "shell_exec", func() error {
		count, err := windows.ResumeThread(proc.Thread)
		if err != nil {
			return fmt.Errorf("启动已登记的命令: %w", err)
		}
		if count != 1 {
			return fmt.Errorf("命令线程挂起状态异常 (%d)", count)
		}
		return nil
	})
	if err != nil {
		return "", 0, errors.Join(err, stopShellJob(job))
	}

	result := make(chan string, 1)
	go func() {
		var output shellJobOutput
		_, _ = io.Copy(&output, reader)
		result <- output.String()
	}()
	exitCode, execErr := waitShell(ctx, proc.Process)
	stopErr := stopShellJob(job)
	if stopErr != nil {
		_ = windows.CloseHandle(job)
		job = 0
		_ = reader.Close()
	}
	select {
	case output := <-result:
		return output, exitCode, errors.Join(execErr, stopErr)
	case <-time.After(jobStopTimeout):
		_ = reader.Close()
		return "", exitCode, errors.Join(execErr, stopErr, errors.New("命令输出未正常关闭，结果待核验"))
	}
}

func newShellJob() (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, fmt.Errorf("创建命令进程组: %w", err)
	}
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		windows.CloseHandle(job)
		return 0, fmt.Errorf("设置命令进程组限制: %w", err)
	}
	return job, nil
}

func startSuspendedShell(job windows.Handle, dir, command string, stdin, output *os.File) (windows.ProcessInformation, error) {
	var proc windows.ProcessInformation
	program, err := windowsShellProgram()
	if err != nil {
		return proc, err
	}
	appName, err := windows.UTF16PtrFromString(program)
	if err != nil {
		return proc, fmt.Errorf("转换解释器路径: %w", err)
	}
	cmdLine, err := windows.UTF16PtrFromString(windowsShellCommandLine(program, command))
	if err != nil {
		return proc, fmt.Errorf("转换命令参数: %w", err)
	}
	cwd, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return proc, fmt.Errorf("转换命令工作目录: %w", err)
	}

	attributes, err := windows.NewProcThreadAttributeList(2)
	if err != nil {
		return proc, fmt.Errorf("初始化命令启动属性: %w", err)
	}
	defer attributes.Delete()
	current := windows.CurrentProcess()
	var inherited [2]windows.Handle
	for index, file := range []*os.File{stdin, output} {
		if err := windows.DuplicateHandle(current, windows.Handle(file.Fd()), current, &inherited[index],
			0, true, windows.DUPLICATE_SAME_ACCESS); err != nil {
			return proc, fmt.Errorf("登记命令标准输入和输出: %w", err)
		}
		defer windows.CloseHandle(inherited[index])
	}
	if err := attributes.Update(windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST, unsafe.Pointer(&inherited[0]), unsafe.Sizeof(inherited)); err != nil {
		return proc, fmt.Errorf("限制命令继承句柄: %w", err)
	}
	if err := attributes.Update(processJobList, unsafe.Pointer(&job), unsafe.Sizeof(job)); err != nil {
		return proc, fmt.Errorf("登记命令进程组: %w", err)
	}

	info := windows.StartupInfoEx{ProcThreadAttributeList: attributes.List()}
	info.Cb = uint32(unsafe.Sizeof(info))
	info.Flags = windows.STARTF_USESTDHANDLES
	info.StdInput, info.StdOutput, info.StdErr = inherited[0], inherited[1], inherited[1]
	env := shellJobEnvironment()
	flags := uint32(windows.CREATE_SUSPENDED | windows.CREATE_NO_WINDOW | windows.EXTENDED_STARTUPINFO_PRESENT | windows.CREATE_UNICODE_ENVIRONMENT)
	if err := windows.CreateProcess(appName, cmdLine, nil, nil, true, flags, &env[0], cwd, &info.StartupInfo, &proc); err != nil {
		return proc, fmt.Errorf("创建受管命令进程: %w", err)
	}
	jobMember := struct {
		assigned, listed uint32
		firstPID         uintptr
	}{}
	memberErr := windows.QueryInformationJobObject(job, windows.JobObjectBasicProcessIdList,
		uintptr(unsafe.Pointer(&jobMember)), uint32(unsafe.Sizeof(jobMember)), nil)
	if memberErr != nil || jobMember.listed != 1 || jobMember.firstPID != uintptr(proc.ProcessId) {
		_ = windows.TerminateProcess(proc.Process, 1)
		_ = windows.CloseHandle(proc.Process)
		_ = windows.CloseHandle(proc.Thread)
		return windows.ProcessInformation{}, errors.New("无法确认命令进程已加入受管进程组")
	}
	return proc, nil
}

func shellJobEnvironment() []uint16 {
	keys := []string{"APPDATA", "COMSPEC", "HOMEDRIVE", "HOMEPATH", "LOCALAPPDATA", "NUMBER_OF_PROCESSORS",
		"PATH", "PATHEXT", "PROCESSOR_ARCHITECTURE", "PROGRAMDATA", "PROGRAMFILES", "PROGRAMFILES(X86)",
		"SYSTEMDRIVE", "SYSTEMROOT", "TEMP", "TMP", "USERDOMAIN", "USERNAME", "USERPROFILE", "WINDIR"}
	sort.Strings(keys)
	values := make([]string, 0, len(keys))
	for _, key := range keys {
		if value, ok := os.LookupEnv(key); ok {
			values = append(values, key+"="+value)
		}
	}
	return utf16.Encode([]rune(strings.Join(values, "\x00") + "\x00\x00"))
}

func waitShell(ctx context.Context, process windows.Handle) (uint32, error) {
	for ctx.Err() == nil {
		status, err := windows.WaitForSingleObject(process, 50)
		if err != nil {
			return 0, fmt.Errorf("等待命令退出: %w", err)
		}
		if status == windows.WAIT_OBJECT_0 {
			var code uint32
			if err := windows.GetExitCodeProcess(process, &code); err != nil {
				return 0, fmt.Errorf("读取命令退出码: %w", err)
			}
			return code, nil
		}
	}
	return 0, ctx.Err()
}

// Windows JOB_OBJECT_BASIC_ACCOUNTING_INFORMATION uses four LARGE_INTEGER and four DWORD fields.
type shellJobAccounting struct {
	times                                 [4]int64
	pageFaults, total, active, terminated uint32
}

func stopShellJob(job windows.Handle) error {
	stopErr := windows.TerminateJobObject(job, 1)
	deadline := time.Now().Add(jobStopTimeout)
	for {
		var accounting shellJobAccounting
		err := windows.QueryInformationJobObject(job, windows.JobObjectBasicAccountingInformation,
			uintptr(unsafe.Pointer(&accounting)), uint32(unsafe.Sizeof(accounting)), nil)
		if err == nil && accounting.active == 0 {
			return nil
		}
		if err != nil || time.Now().After(deadline) {
			return errors.Join(errors.New("命令子进程是否全部停止需要核验"), stopErr, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

type shellJobOutput struct {
	buffer    bytes.Buffer
	truncated bool
}

func (o *shellJobOutput) Write(p []byte) (int, error) {
	length := len(p)
	if remaining := maxShellOutput - o.buffer.Len(); length > remaining {
		o.truncated = true
		p = p[:remaining]
	}
	_, _ = o.buffer.Write(p)
	return length, nil
}

func (o *shellJobOutput) String() string {
	if o.truncated {
		return o.buffer.String() + fmt.Sprintf("\n（输出超过 %d 字节已截断）", maxShellOutput)
	}
	return o.buffer.String()
}
