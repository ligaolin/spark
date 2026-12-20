package terminal

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"spark/app/service/types"
)

// tailUTF8 保留字符串末尾最多 max 字节，并从合法 UTF-8 字符边界开始，
// 避免按字节截断把中文等宽字符切成乱码。
func tailUTF8(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}
	cut := len(s) - max
	for cut < len(s) && !utf8.RuneStart(s[cut]) {
		cut++
	}
	return s[cut:]
}

// 运维面板（systemd / Docker）只允许操作经过严格校验的名称，
// 避免把前端传入的字符串拼进命令时产生命令注入。
var (
	unitNameRe     = regexp.MustCompile(`^[A-Za-z0-9_.@:\\-]+$`)
	containerRefRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.\-]*$`)
)

const maxOpsLogBytes = 512 * 1024

var systemdActions = map[string]string{
	"start":   "start",
	"stop":    "stop",
	"restart": "restart",
	"reload":  "reload",
	"enable":  "enable",
	"disable": "disable",
}

var dockerActions = map[string][]string{
	"start":   {"start"},
	"stop":    {"stop"},
	"restart": {"restart"},
	"pause":   {"pause"},
	"unpause": {"unpause"},
	"remove":  {"rm", "-f"},
}

func validateUnitName(unit string) (string, error) {
	unit = strings.TrimSpace(unit)
	if unit == "" || len(unit) > 256 || !unitNameRe.MatchString(unit) {
		return "", errors.New("非法的服务名")
	}
	return unit, nil
}

func validateContainerRef(ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" || len(ref) > 128 || !containerRefRe.MatchString(ref) {
		return "", errors.New("非法的容器 ID")
	}
	return ref, nil
}

func errorSummary(out string) string {
	msg := strings.TrimSpace(out)
	if msg == "" {
		return "命令执行失败"
	}
	if rs := []rune(msg); len(rs) > 300 {
		msg = string(rs[:300]) + "…"
	}
	return msg
}

// SystemdUnits 列出会话所在服务器上的 systemd 服务单元。
func (t *TerminalService) SystemdUnits(id string) ([]types.SystemdUnit, error) {
	out, code, err := t.runCommandWithTimeout(id, "systemctl list-units --type=service --all --no-pager --no-legend --plain 2>&1", 20*time.Second)
	if err != nil {
		return nil, err
	}
	units := parseSystemdUnits(out)
	if code != 0 && len(units) == 0 {
		return nil, fmt.Errorf("获取 systemd 服务列表失败：%s", errorSummary(out))
	}
	return units, nil
}

// SystemdAction 对指定服务执行 start/stop/restart/reload/enable/disable。
func (t *TerminalService) SystemdAction(id, unit, action string) error {
	u, err := validateUnitName(unit)
	if err != nil {
		return err
	}
	verb, ok := systemdActions[action]
	if !ok {
		return errors.New("不支持的服务操作")
	}
	out, code, err := t.runCommandWithTimeout(id, fmt.Sprintf("systemctl %s %s 2>&1", verb, u), 45*time.Second)
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("systemctl %s 失败：%s", verb, errorSummary(out))
	}
	return nil
}

// SystemdLogs 读取指定服务最近的 journal 日志。
func (t *TerminalService) SystemdLogs(id, unit string, lines int) (string, error) {
	u, err := validateUnitName(unit)
	if err != nil {
		return "", err
	}
	if lines <= 0 {
		lines = 200
	}
	if lines > 2000 {
		lines = 2000
	}
	out, code, err := t.runCommandWithTimeout(id, fmt.Sprintf("journalctl -u %s -n %d --no-pager -o short-iso 2>&1", u, lines), 20*time.Second)
	if err != nil {
		return "", err
	}
	if len(out) > maxOpsLogBytes {
		out = tailUTF8(out, maxOpsLogBytes)
	}
	if code != 0 && strings.TrimSpace(out) == "" {
		return "", fmt.Errorf("读取日志失败（退出码 %d）", code)
	}
	return out, nil
}

// DockerContainers 列出会话所在服务器上的所有容器（含已停止的）。
func (t *TerminalService) DockerContainers(id string) ([]types.DockerContainer, error) {
	out, code, err := t.runCommandWithTimeout(id, `docker ps -a --no-trunc --format '{{json .}}'`, 20*time.Second)
	if err != nil {
		return nil, err
	}
	containers, perr := parseDockerPS(out)
	if code != 0 && len(containers) == 0 {
		return nil, fmt.Errorf("获取 Docker 容器列表失败（请确认服务器已安装 Docker 且当前用户有权限访问）：%s", errorSummary(out))
	}
	if perr != nil && len(containers) == 0 {
		return nil, fmt.Errorf("解析 Docker 输出失败：%v", perr)
	}
	return containers, nil
}

// DockerAction 对指定容器执行 start/stop/restart/pause/unpause/remove。
func (t *TerminalService) DockerAction(id, container, action string) error {
	ref, err := validateContainerRef(container)
	if err != nil {
		return err
	}
	args, ok := dockerActions[action]
	if !ok {
		return errors.New("不支持的容器操作")
	}
	cmd := "docker " + strings.Join(args, " ") + " " + ref + " 2>&1"
	out, code, err := t.runCommandWithTimeout(id, cmd, 45*time.Second)
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("docker %s 失败：%s", strings.Join(args, " "), errorSummary(out))
	}
	return nil
}

// DockerLogs 读取指定容器最近的日志输出。
func (t *TerminalService) DockerLogs(id, container string, lines int) (string, error) {
	ref, err := validateContainerRef(container)
	if err != nil {
		return "", err
	}
	if lines <= 0 {
		lines = 200
	}
	if lines > 2000 {
		lines = 2000
	}
	out, code, err := t.runCommandWithTimeout(id, fmt.Sprintf("docker logs --tail %d %s 2>&1", lines, ref), 20*time.Second)
	if err != nil {
		return "", err
	}
	if len(out) > maxOpsLogBytes {
		out = tailUTF8(out, maxOpsLogBytes)
	}
	if code != 0 && strings.TrimSpace(out) == "" {
		return "", fmt.Errorf("读取容器日志失败（退出码 %d）", code)
	}
	return out, nil
}

// parseSystemdUnits 解析 `systemctl list-units` 的文本输出。
func parseSystemdUnits(out string) []types.SystemdUnit {
	units := make([]types.SystemdUnit, 0, 64)
	for _, raw := range strings.Split(out, "\n") {
		line := strings.TrimSpace(raw)
		// 失败单元/部分版本会带 ●、*、× 前缀标记
		line = strings.TrimLeft(line, "●*× ")
		if line == "" {
			continue
		}
		f := strings.Fields(line)
		if len(f) < 4 || !strings.Contains(f[0], ".") {
			continue
		}
		desc := ""
		if len(f) > 4 {
			desc = strings.Join(f[4:], " ")
		}
		units = append(units, types.SystemdUnit{
			Unit:        f[0],
			Load:        f[1],
			Active:      f[2],
			Sub:         f[3],
			Description: desc,
		})
	}
	return units
}

// ---------- crontab 管理 ----------

const cronDisabledPrefix = "#spark-disabled "

var (
	cronAtomRe   = regexp.MustCompile(`^[0-9A-Za-z*/,?LW#-]+$`)
	cronKeywords = map[string]bool{
		"@reboot": true, "@yearly": true, "@annually": true, "@monthly": true,
		"@weekly": true, "@daily": true, "@midnight": true, "@hourly": true,
	}
)

// validateCronSchedule 校验 5 段 cron 表达式或 @daily 等关键字。
func validateCronSchedule(schedule string) (string, error) {
	s := strings.Join(strings.Fields(schedule), " ")
	if s == "" || len(s) > 128 {
		return "", errors.New("定时表达式不能为空且不能超过 128 字符")
	}
	if strings.HasPrefix(s, "@") {
		low := strings.ToLower(s)
		if !cronKeywords[low] {
			return "", errors.New("不支持的定时关键字")
		}
		return low, nil
	}
	fields := strings.Fields(s)
	if len(fields) != 5 {
		return "", errors.New("定时表达式需为 5 段（分 时 日 月 周）或 @daily 等关键字")
	}
	for _, f := range fields {
		if len(f) > 32 || !cronAtomRe.MatchString(f) {
			return "", errors.New("定时表达式包含非法字符")
		}
	}
	return strings.Join(fields, " "), nil
}

// validateCronCommand 校验命令：非空、单行、长度受限。
func validateCronCommand(command string) (string, error) {
	c := strings.TrimSpace(command)
	if c == "" {
		return "", errors.New("命令不能为空")
	}
	if len(c) > 4096 {
		return "", errors.New("命令过长（最多 4096 字符）")
	}
	if strings.ContainsAny(c, "\r\n") {
		return "", errors.New("命令不能包含换行")
	}
	return c, nil
}

// splitCronFields 取出前 n 个空白分隔字段，rest 为剩余的命令原文。
func splitCronFields(line string, n int) (fields []string, rest string, ok bool) {
	rest = strings.TrimSpace(line)
	for i := 0; i < n; i++ {
		idx := strings.IndexAny(rest, " \t")
		if idx < 0 {
			return nil, "", false
		}
		fields = append(fields, rest[:idx])
		rest = strings.TrimLeft(rest[idx:], " \t")
	}
	if rest == "" {
		return nil, "", false
	}
	return fields, rest, true
}

// parseCronJobLine 解析一行启用的任务，返回定时表达式与命令。
func parseCronJobLine(line string) (schedule, command string, ok bool) {
	line = strings.TrimSpace(line)
	if line == "" || strings.HasPrefix(line, "#") {
		return "", "", false
	}
	if strings.HasPrefix(line, "@") {
		fields, rest, ok := splitCronFields(line, 1)
		if !ok {
			return "", "", false
		}
		return fields[0], rest, true
	}
	fields, rest, ok := splitCronFields(line, 5)
	if !ok {
		return "", "", false
	}
	return strings.Join(fields, " "), rest, true
}

// parseCrontab 解析 crontab 原文，忽略普通注释与环境变量行。
func parseCrontab(raw string) []types.CronJob {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	jobs := make([]types.CronJob, 0, 8)
	for i, line := range strings.Split(raw, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		enabled := true
		if strings.HasPrefix(trimmed, cronDisabledPrefix) {
			enabled = false
			trimmed = strings.TrimSpace(strings.TrimPrefix(trimmed, cronDisabledPrefix))
		} else if strings.HasPrefix(trimmed, "#") {
			continue
		}
		sched, cmd, ok := parseCronJobLine(trimmed)
		if !ok {
			continue
		}
		jobs = append(jobs, types.CronJob{
			LineNo:   i + 1,
			Schedule: sched,
			Command:  cmd,
			Enabled:  enabled,
		})
	}
	return jobs
}

func (t *TerminalService) readCrontab(id string) (string, error) {
	out, code, err := t.runCommandWithTimeout(id, "crontab -l 2>&1", 15*time.Second)
	if err != nil {
		return "", err
	}
	if code != 0 {
		low := strings.ToLower(out)
		if strings.Contains(low, "no crontab") {
			return "", nil // 尚未创建 crontab，视为空
		}
		return "", fmt.Errorf("读取 crontab 失败：%s", errorSummary(out))
	}
	return strings.ReplaceAll(out, "\r\n", "\n"), nil
}

func (t *TerminalService) writeCrontab(id, content string) error {
	if content != "" && !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	// 通过 stdin 写入 `crontab -`，避免在远端落临时文件
	cmd := "printf '%s' " + shQuote(content) + " | crontab - 2>&1"
	out, code, err := t.runCommandWithTimeout(id, cmd, 15*time.Second)
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("写入 crontab 失败：%s", errorSummary(out))
	}
	return nil
}

func (t *TerminalService) crontabLines(id string) ([]string, error) {
	raw, err := t.readCrontab(id)
	if err != nil {
		return nil, err
	}
	if raw == "" {
		return []string{}, nil
	}
	raw = strings.TrimSuffix(raw, "\n")
	return strings.Split(raw, "\n"), nil
}

// CronList 列出当前用户的 crontab 任务。
func (t *TerminalService) CronList(id string) ([]types.CronJob, error) {
	raw, err := t.readCrontab(id)
	if err != nil {
		return nil, err
	}
	return parseCrontab(raw), nil
}

// CronAdd 新增一条定时任务。
func (t *TerminalService) CronAdd(id, schedule, command string) error {
	sched, err := validateCronSchedule(schedule)
	if err != nil {
		return err
	}
	cmd, err := validateCronCommand(command)
	if err != nil {
		return err
	}
	lines, err := t.crontabLines(id)
	if err != nil {
		return err
	}
	lines = append(lines, sched+" "+cmd)
	return t.writeCrontab(id, strings.Join(lines, "\n"))
}

// CronUpdate 修改指定行号的定时任务，保留其启用/禁用状态。
func (t *TerminalService) CronUpdate(id string, lineNo int, schedule, command string) error {
	sched, err := validateCronSchedule(schedule)
	if err != nil {
		return err
	}
	cmd, err := validateCronCommand(command)
	if err != nil {
		return err
	}
	lines, err := t.crontabLines(id)
	if err != nil {
		return err
	}
	idx := lineNo - 1
	if idx < 0 || idx >= len(lines) {
		return errors.New("任务不存在，请刷新后重试")
	}
	trimmed := strings.TrimSpace(lines[idx])
	disabled := false
	if strings.HasPrefix(trimmed, cronDisabledPrefix) {
		disabled = true
		trimmed = strings.TrimSpace(strings.TrimPrefix(trimmed, cronDisabledPrefix))
	}
	if _, _, ok := parseCronJobLine(trimmed); !ok {
		return errors.New("该行不是可编辑的定时任务")
	}
	line := sched + " " + cmd
	if disabled {
		line = cronDisabledPrefix + line
	}
	lines[idx] = line
	return t.writeCrontab(id, strings.Join(lines, "\n"))
}

// CronToggle 启用或禁用指定行号的定时任务（通过注释标记实现）。
func (t *TerminalService) CronToggle(id string, lineNo int, enabled bool) error {
	lines, err := t.crontabLines(id)
	if err != nil {
		return err
	}
	idx := lineNo - 1
	if idx < 0 || idx >= len(lines) {
		return errors.New("任务不存在，请刷新后重试")
	}
	trimmed := strings.TrimSpace(lines[idx])
	if enabled {
		if !strings.HasPrefix(trimmed, cronDisabledPrefix) {
			return nil // 已经是启用状态
		}
		lines[idx] = strings.TrimSpace(strings.TrimPrefix(trimmed, cronDisabledPrefix))
	} else {
		if strings.HasPrefix(trimmed, "#") {
			return nil // 已经是注释/禁用状态
		}
		if _, _, ok := parseCronJobLine(trimmed); !ok {
			return errors.New("该行不是可管理的定时任务")
		}
		lines[idx] = cronDisabledPrefix + trimmed
	}
	return t.writeCrontab(id, strings.Join(lines, "\n"))
}

// CronRemove 删除指定行号的定时任务。
func (t *TerminalService) CronRemove(id string, lineNo int) error {
	lines, err := t.crontabLines(id)
	if err != nil {
		return err
	}
	idx := lineNo - 1
	if idx < 0 || idx >= len(lines) {
		return errors.New("任务不存在，请刷新后重试")
	}
	trimmed := strings.TrimSpace(lines[idx])
	if strings.HasPrefix(trimmed, cronDisabledPrefix) {
		trimmed = strings.TrimSpace(strings.TrimPrefix(trimmed, cronDisabledPrefix))
	}
	if _, _, ok := parseCronJobLine(trimmed); !ok {
		return errors.New("该行不是可删除的定时任务")
	}
	lines = append(lines[:idx], lines[idx+1:]...)
	return t.writeCrontab(id, strings.Join(lines, "\n"))
}

type dockerPSLine struct {
	ID        string `json:"ID"`
	Names     string `json:"Names"`
	Image     string `json:"Image"`
	State     string `json:"State"`
	Status    string `json:"Status"`
	Ports     string `json:"Ports"`
	CreatedAt string `json:"CreatedAt"`
}

// parseDockerPS 解析 `docker ps --format '{{json .}}'` 的逐行 JSON 输出。
func parseDockerPS(out string) ([]types.DockerContainer, error) {
	containers := make([]types.DockerContainer, 0, 16)
	var firstErr error
	for _, raw := range strings.Split(out, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || !strings.HasPrefix(line, "{") {
			continue
		}
		var d dockerPSLine
		if err := json.Unmarshal([]byte(line), &d); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if d.ID == "" {
			continue
		}
		containers = append(containers, types.DockerContainer{
			ID:      d.ID,
			Name:    strings.TrimPrefix(d.Names, "/"),
			Image:   d.Image,
			State:   d.State,
			Status:  d.Status,
			Ports:   d.Ports,
			Created: d.CreatedAt,
		})
	}
	if len(containers) == 0 && firstErr != nil {
		return nil, firstErr
	}
	return containers, nil
}
