package main

import (
	"errors"
	"fmt"

	"github.com/dingxyang/localterm/internal/sftpfs"
	"github.com/dingxyang/localterm/internal/store"
)

func (e *editor) showField(field string) {
	switch field {
	case "startupCommand":
		e.page = connectionStartup
	case "projectTitle", "projectIcon", "projectImage":
		if e.entry.IsProject() {
			e.page = connectionAppearance
		}
	case "portForwards":
		e.page = connectionTunnels
	case "proxyJump", "proxyUrl", "noProxy":
		e.page = connectionProxy
	default:
		e.page = connectionGeneral
	}
}

func localProxyEnv(e store.Entry) []string {
	var env []string
	if e.ProxyURL != "" {
		for _, name := range []string{"http_proxy", "https_proxy", "all_proxy", "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY"} {
			env = append(env, name+"="+e.ProxyURL)
		}
	}
	if e.NoProxy != "" {
		env = append(env, "no_proxy="+e.NoProxy, "NO_PROXY="+e.NoProxy)
	}
	return env
}

func (a *localTerm) kindLabel(k store.EntryKind) string {
	switch k {
	case store.Category:
		return a.tr("分组", "Group")
	case store.Host:
		return a.tr("远程主机", "SSH host")
	default:
		return a.tr("本地工作目录", "Local directory")
	}
}

type connectionDrag string

func (a *localTerm) formatError(err error) string {
	if err == nil {
		return ""
	}
	var ve *store.ValidationError
	if errors.As(err, &ve) {
		switch ve.Code {
		case store.ErrNameSingleLine:
			return a.tr("请输入单行名称", "Enter a single-line name")
		case store.ErrProjectTitleSingleLine:
			return a.tr("请输入单行项目页签文字", "Enter a single-line project tab title")
		case store.ErrProjectIconInvalid:
			return a.tr("请输入简短的项目图标，例如一个 Emoji", "Enter a short project icon, such as an emoji")
		case store.ErrStartupCommandInvalid:
			return a.tr("启动命令不能包含空字符（NUL）", "Startup command cannot contain a NUL character")
		case store.ErrLocalProxyURLInvalid:
			return a.tr("请输入有效的 HTTP、HTTPS 或 SOCKS5 代理地址", "Enter a valid HTTP, HTTPS, or SOCKS5 proxy URL")
		case store.ErrLocalProxyBypassInvalid:
			return a.tr("请输入单行代理绕过列表", "Enter a single-line proxy bypass list")
		case store.ErrIdentityFilePath:
			return a.tr("请输入 SSH 私钥的绝对路径或以 ~/ 开头的路径", "Enter an absolute SSH private key path or one starting with ~/")
		case store.ErrSSHHostInvalid:
			return a.tr("请输入 SSH 别名、主机地址或 IP，用户名和端口请填在单独的字段", "Enter an SSH alias, host address, or IP (put user and port in their own fields)")
		case store.ErrSSHUserInvalid:
			return a.tr("SSH 用户名包含无效字符", "SSH username contains invalid characters")
		case store.ErrSSHPortInvalid:
			return a.tr("端口必须是 1 到 65535 之间的整数", "Port must be an integer between 1 and 65535")
		case store.ErrSSHProxyJumpInvalid:
			return a.tr("请输入有效的单行跳板机（ProxyJump）地址", "Enter a valid single-line ProxyJump value")
		case store.ErrSSHKeepAliveInvalid:
			return a.tr("心跳保活间隔必须是 0 到 86400 之间的整数（秒）", "ServerAliveInterval must be an integer between 0 and 86400 seconds")
		case store.ErrSSHPortForwardInvalid:
			return a.tr("端口转发格式无效（示例：-L 8080:127.0.0.1:80）：", "Invalid port forward (e.g. -L 8080:127.0.0.1:80): ") + ve.Detail
		case store.ErrSSHExtraArgsInvalid:
			return a.tr("附加 SSH 参数语法无效或包含非法字符", "Extra SSH arguments have invalid syntax or control characters")
		case store.ErrUnknownEntryKind:
			return a.tr("未知的条目类型", "Unknown entry type")
		case store.ErrDirNotAbs:
			return a.tr("请选择目录或输入绝对路径", "Choose a directory or enter an absolute path")
		case store.ErrDirAccess:
			return fmt.Sprintf(a.tr("无法访问目录 %q：%v", "Could not access directory %q: %v"), ve.Detail, ve.Cause)
		case store.ErrNotDirectory:
			return fmt.Sprintf(a.tr("%q 不是目录", "%q is not a directory"), ve.Detail)
		case store.ErrTreeInvalidEntry:
			return a.tr("连接树中存在无效条目", "Connection tree contains an invalid entry")
		case store.ErrTreeInvalidGroup:
			return a.tr("连接树中存在无效的分组关系", "Connection tree contains an invalid group hierarchy")
		case store.ErrIconTooLarge:
			return a.tr("图片大小不能超过 8 MB", "Image exceeds 8 MB")
		case store.ErrIconInvalidFormat:
			return a.tr("请选择 PNG 或 JPEG 图片", "Choose a PNG or JPEG image")
		case store.ErrIconInvalidDimensions:
			return a.tr("图片尺寸必须在 1 到 4096 像素之间", "Image dimensions must be between 1 and 4096 pixels")
		case store.ErrQuickCommandName:
			return a.tr("请输入单行名称。", "Enter a single-line name.")
		case store.ErrQuickCommandBody:
			return a.tr("请输入命令内容。", "Enter a command.")
		case store.ErrSettingsUnavailable:
			return a.tr("无法访问设置存储目录。", "Settings storage is unavailable.")
		case store.ErrDuplicateShortcut:
			return a.tr("快捷键重复：", "Shortcut already assigned: ") + ve.Detail
		case store.ErrAgentArgsSingleLine:
			return ve.Detail + a.tr(" 的启动参数必须为单行。", " launch arguments must be on one line.")
		case store.ErrSavingEntries:
			return a.tr("正在保存连接树，请稍后再试", "Connections are being saved. Try again shortly.")
		}
	}
	var se *sftpfs.Error
	if errors.As(err, &se) {
		switch se.Code {
		case sftpfs.ErrInvalidFileName:
			return fmt.Sprintf(a.tr("文件名无效：%q", "Invalid file name: %q"), se.Target)
		case sftpfs.ErrUnsupportedFileType:
			return fmt.Sprintf(a.tr("不支持的文件类型：%s", "Unsupported file type: %s"), se.Target)
		case sftpfs.ErrNotDirectory:
			return fmt.Sprintf(a.tr("%s 不是目录", "%s is not a directory"), se.Target)
		case sftpfs.ErrSSHSessionExited:
			return a.tr("SSH 会话已退出", "SSH session exited")
		case sftpfs.ErrSFTPDisconnected:
			return a.tr("SFTP 连接已断开", "SFTP connection closed")
		}
	}
	return err.Error()
}
