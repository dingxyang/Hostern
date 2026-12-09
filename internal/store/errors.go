package store

import "fmt"

type ErrorCode string

const (
	ErrNameSingleLine          ErrorCode = "name_single_line"
	ErrProjectTitleSingleLine  ErrorCode = "project_title_single_line"
	ErrProjectIconInvalid      ErrorCode = "project_icon_invalid"
	ErrStartupCommandInvalid   ErrorCode = "startup_command_invalid"
	ErrLocalProxyURLInvalid    ErrorCode = "local_proxy_url_invalid"
	ErrLocalProxyBypassInvalid ErrorCode = "local_proxy_bypass_invalid"
	ErrIdentityFilePath        ErrorCode = "identity_file_path"
	ErrSSHHostInvalid          ErrorCode = "ssh_host_invalid"
	ErrSSHUserInvalid          ErrorCode = "ssh_user_invalid"
	ErrSSHPortInvalid          ErrorCode = "ssh_port_invalid"
	ErrSSHProxyJumpInvalid     ErrorCode = "ssh_proxy_jump_invalid"
	ErrSSHKeepAliveInvalid     ErrorCode = "ssh_keep_alive_invalid"
	ErrSSHPortForwardInvalid   ErrorCode = "ssh_port_forward_invalid"
	ErrSSHExtraArgsInvalid     ErrorCode = "ssh_extra_args_invalid"
	ErrUnknownEntryKind        ErrorCode = "unknown_entry_kind"
	ErrDirNotAbs               ErrorCode = "dir_not_abs"
	ErrDirAccess               ErrorCode = "dir_access"
	ErrNotDirectory            ErrorCode = "not_directory"
	ErrTreeInvalidEntry        ErrorCode = "tree_invalid_entry"
	ErrTreeInvalidGroup        ErrorCode = "tree_invalid_group"
	ErrIconTooLarge            ErrorCode = "icon_too_large"
	ErrIconInvalidFormat       ErrorCode = "icon_invalid_format"
	ErrIconInvalidDimensions   ErrorCode = "icon_invalid_dimensions"
	ErrQuickCommandName        ErrorCode = "quick_command_name"
	ErrQuickCommandBody        ErrorCode = "quick_command_body"
	ErrSettingsUnavailable     ErrorCode = "settings_unavailable"
	ErrDuplicateShortcut       ErrorCode = "duplicate_shortcut"
	ErrAgentArgsSingleLine     ErrorCode = "agent_args_single_line"
	ErrSavingEntries           ErrorCode = "saving_entries"
)

type ValidationError struct {
	Code   ErrorCode
	Field  string
	Detail string
	Cause  error
}

func (e *ValidationError) Error() string {
	switch e.Code {
	case ErrNameSingleLine:
		return "enter a single-line name"
	case ErrProjectTitleSingleLine:
		return "enter a single-line project tab title"
	case ErrProjectIconInvalid:
		return "enter a short project icon, such as an emoji"
	case ErrStartupCommandInvalid:
		return "startup command cannot contain a NUL character"
	case ErrLocalProxyURLInvalid:
		return "enter an HTTP, HTTPS, or SOCKS5 proxy URL"
	case ErrLocalProxyBypassInvalid:
		return "enter a single-line proxy bypass list"
	case ErrIdentityFilePath:
		return "enter an absolute SSH private key path or one starting with ~/"
	case ErrSSHHostInvalid:
		return "enter an SSH alias, host address, or IP (put user and port in their own fields)"
	case ErrSSHUserInvalid:
		return "SSH username contains invalid characters"
	case ErrSSHPortInvalid:
		return "port must be an integer between 1 and 65535"
	case ErrSSHProxyJumpInvalid:
		return "enter a valid single-line ProxyJump value"
	case ErrSSHKeepAliveInvalid:
		return "ServerAliveInterval must be between 0 and 86400 seconds"
	case ErrSSHPortForwardInvalid:
		return fmt.Sprintf("invalid port forward specification: %s", e.Detail)
	case ErrSSHExtraArgsInvalid:
		return "extra SSH arguments contain invalid syntax or control characters"
	case ErrUnknownEntryKind:
		return "unknown entry type"
	case ErrDirNotAbs:
		return "choose a directory or enter an absolute path"
	case ErrDirAccess:
		if e.Cause != nil {
			return fmt.Sprintf("could not access directory %q: %v", e.Detail, e.Cause)
		}
		return fmt.Sprintf("could not access directory %q", e.Detail)
	case ErrNotDirectory:
		return fmt.Sprintf("%q is not a directory", e.Detail)
	case ErrTreeInvalidEntry:
		return "connection tree contains an invalid entry"
	case ErrTreeInvalidGroup:
		return "connection tree contains an invalid group hierarchy"
	case ErrIconTooLarge:
		return "image exceeds 8 MB"
	case ErrIconInvalidFormat:
		return "choose a PNG or JPEG image"
	case ErrIconInvalidDimensions:
		return "image dimensions must be between 1 and 4096 pixels"
	case ErrQuickCommandName:
		return "enter a single-line name"
	case ErrQuickCommandBody:
		return "enter a command"
	case ErrSettingsUnavailable:
		return "settings storage is unavailable"
	case ErrDuplicateShortcut:
		return fmt.Sprintf("shortcut already assigned: %s", e.Detail)
	case ErrAgentArgsSingleLine:
		return fmt.Sprintf("%s launch arguments must be on one line", e.Detail)
	case ErrSavingEntries:
		return "connections are being saved; try again shortly"
	default:
		if e.Cause != nil {
			return e.Cause.Error()
		}
		if e.Detail != "" {
			return e.Detail
		}
		return string(e.Code)
	}
}

func (e *ValidationError) Unwrap() error {
	return e.Cause
}
