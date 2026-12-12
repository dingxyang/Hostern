package i18n

import (
	"errors"
	"fmt"

	"github.com/dingxyang/localterm/internal/sftpfs"
	"github.com/dingxyang/localterm/internal/store"
)

func FormatError(err error, tr func(string, string) string) string {
	if err == nil {
		return ""
	}
	var ve *store.ValidationError
	if errors.As(err, &ve) {
		switch ve.Code {
		case store.ErrNameSingleLine:
			return tr("请输入单行名称", "Enter a single-line name")
		case store.ErrProjectTitleSingleLine:
			return tr("请输入单行项目页签文字", "Enter a single-line project tab title")
		case store.ErrProjectIconInvalid:
			return tr("请输入简短的项目图标，例如一个 Emoji", "Enter a short project icon, such as an emoji")
		case store.ErrStartupCommandInvalid:
			return tr("启动命令不能包含空字符（NUL）", "Startup command cannot contain a NUL character")
		case store.ErrLocalProxyURLInvalid:
			return tr("请输入有效的 HTTP、HTTPS 或 SOCKS5 代理地址", "Enter a valid HTTP, HTTPS, or SOCKS5 proxy URL")
		case store.ErrLocalProxyBypassInvalid:
			return tr("请输入单行代理绕过列表", "Enter a single-line proxy bypass list")
		case store.ErrIdentityFilePath:
			return tr("请输入 SSH 私钥的绝对路径或以 ~/ 开头的路径", "Enter an absolute SSH private key path or one starting with ~/")
		case store.ErrSSHHostInvalid:
			return tr("请输入 SSH 别名、主机地址或 IP，用户名和端口请填在单独的字段", "Enter an SSH alias, host address, or IP (put user and port in their own fields)")
		case store.ErrSSHUserInvalid:
			return tr("SSH 用户名包含无效字符", "SSH username contains invalid characters")
		case store.ErrSSHPortInvalid:
			return tr("端口必须是 1 到 65535 之间的整数", "Port must be an integer between 1 and 65535")
		case store.ErrSSHProxyJumpInvalid:
			return tr("请输入有效的单行跳板机（ProxyJump）地址", "Enter a valid single-line ProxyJump value")
		case store.ErrSSHKeepAliveInvalid:
			return tr("心跳保活间隔必须是 0 到 86400 之间的整数（秒）", "ServerAliveInterval must be an integer between 0 and 86400 seconds")
		case store.ErrSSHPortForwardInvalid:
			return tr("端口转发格式无效（示例：-L 8080:127.0.0.1:80）：", "Invalid port forward (e.g. -L 8080:127.0.0.1:80): ") + ve.Detail
		case store.ErrSSHExtraArgsInvalid:
			return tr("附加 SSH 参数语法无效或包含非法字符", "Extra SSH arguments have invalid syntax or control characters")
		case store.ErrUnknownEntryKind:
			return tr("未知的条目类型", "Unknown entry type")
		case store.ErrDirNotAbs:
			return tr("请选择目录或输入绝对路径", "Choose a directory or enter an absolute path")
		case store.ErrDirAccess:
			return fmt.Sprintf(tr("无法访问目录 %q：%v", "Could not access directory %q: %v"), ve.Detail, ve.Cause)
		case store.ErrNotDirectory:
			return fmt.Sprintf(tr("%q 不是目录", "%q is not a directory"), ve.Detail)
		case store.ErrTreeInvalidEntry:
			return tr("连接树中存在无效条目", "Connection tree contains an invalid entry")
		case store.ErrTreeInvalidGroup:
			return tr("连接树中存在无效的分组关系", "Connection tree contains an invalid group hierarchy")
		case store.ErrIconTooLarge:
			return tr("图片大小不能超过 8 MB", "Image exceeds 8 MB")
		case store.ErrIconInvalidFormat:
			return tr("请选择 PNG 或 JPEG 图片", "Choose a PNG or JPEG image")
		case store.ErrIconInvalidDimensions:
			return tr("图片尺寸必须在 1 到 4096 像素之间", "Image dimensions must be between 1 and 4096 pixels")
		case store.ErrQuickCommandName:
			return tr("请输入单行名称。", "Enter a single-line name.")
		case store.ErrQuickCommandBody:
			return tr("请输入命令内容。", "Enter a command.")
		case store.ErrSettingsUnavailable:
			return tr("无法访问设置存储目录。", "Settings storage is unavailable.")
		case store.ErrDuplicateShortcut:
			return tr("快捷键重复：", "Shortcut already assigned: ") + ve.Detail
		case store.ErrAgentArgsSingleLine:
			return ve.Detail + tr(" 的启动参数必须为单行。", " launch arguments must be on one line.")
		case store.ErrSavingEntries:
			return tr("正在保存连接树，请稍后再试", "Connections are being saved. Try again shortly.")
		}
	}
	var se *sftpfs.Error
	if errors.As(err, &se) {
		switch se.Code {
		case sftpfs.ErrInvalidFileName:
			return fmt.Sprintf(tr("文件名无效：%q", "Invalid file name: %q"), se.Target)
		case sftpfs.ErrUnsupportedFileType:
			return fmt.Sprintf(tr("不支持的文件类型：%s", "Unsupported file type: %s"), se.Target)
		case sftpfs.ErrNotDirectory:
			return fmt.Sprintf(tr("%s 不是目录", "%s is not a directory"), se.Target)
		case sftpfs.ErrSSHSessionExited:
			return tr("SSH 会话已退出", "SSH session exited")
		case sftpfs.ErrSFTPDisconnected:
			return tr("SFTP 连接已断开", "SFTP connection closed")
		}
	}
	return err.Error()
}
