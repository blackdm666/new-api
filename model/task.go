package model

import (
	"bytes"
	"context"
	"database/sql/driver"
	"encoding/json"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	commonRelay "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"gorm.io/gorm"
)

type TaskStatus string

func (t TaskStatus) ToVideoStatus() string {
	var status string
	switch t {
	case TaskStatusNotStart, TaskStatusQueued, TaskStatusSubmitted:
		status = dto.VideoStatusQueued
	case TaskStatusInProgress:
		status = dto.VideoStatusInProgress
	case TaskStatusSuccess:
		status = dto.VideoStatusCompleted
	case TaskStatusFailure:
		status = dto.VideoStatusFailed
	default:
		status = dto.VideoStatusUnknown // Default fallback
	}
	return status
}

const (
	TaskStatusNotStart   TaskStatus = "NOT_START"
	TaskStatusSubmitted             = "SUBMITTED"
	TaskStatusQueued                = "QUEUED"
	TaskStatusInProgress            = "IN_PROGRESS"
	TaskStatusFailure               = "FAILURE"
	TaskStatusSuccess               = "SUCCESS"
	TaskStatusUnknown               = "UNKNOWN"
)

// TaskRefundLegacyCutoff separates tasks created before timeout refunds were
// introduced. Those legacy tasks are failed without an automatic refund.
const TaskRefundLegacyCutoff int64 = 1771718400 // 2026-02-22 00:00:00 UTC

type Task struct {
	ID         int64                 `json:"id" gorm:"primary_key;AUTO_INCREMENT"`
	CreatedAt  int64                 `json:"created_at" gorm:"index"`
	UpdatedAt  int64                 `json:"updated_at"`
	TaskID     string                `json:"task_id" gorm:"type:varchar(191);index"` // 第三方id，不一定有/ song id\ Task id
	Platform   constant.TaskPlatform `json:"platform" gorm:"type:varchar(30);index"` // 平台
	UserId     int                   `json:"user_id" gorm:"index"`
	Group      string                `json:"group" gorm:"type:varchar(50)"` // 修正计费用
	ChannelId  int                   `json:"channel_id" gorm:"index"`
	Quota      int                   `json:"quota"`
	Action     string                `json:"action" gorm:"type:varchar(40);index"` // 任务类型, song, lyrics, description-mode
	Status     TaskStatus            `json:"status" gorm:"type:varchar(20);index"` // 任务状态
	FailReason string                `json:"fail_reason"`
	SubmitTime int64                 `json:"submit_time" gorm:"index"`
	StartTime  int64                 `json:"start_time" gorm:"index"`
	FinishTime int64                 `json:"finish_time" gorm:"index"`
	Progress   string                `json:"progress" gorm:"type:varchar(20);index"`
	// ModelName mirrors the model the user requested (Properties.OriginModelName)
	// in a plain indexed column so task logs can be searched by model.
	ModelName   string     `json:"-" gorm:"type:varchar(191);index;default:''"`
	Properties  Properties `json:"properties" gorm:"type:json"`
	Username    string     `json:"username,omitempty" gorm:"-"`
	ChannelName string     `json:"channel_name,omitempty" gorm:"-"`
	// 禁止返回给用户，内部可能包含key等隐私信息
	PrivateData TaskPrivateData `json:"-" gorm:"column:private_data;type:json"`
	Data        json.RawMessage `json:"data" gorm:"type:json"`
}

func (t *Task) SetData(data any) {
	b, _ := common.Marshal(data)
	t.Data = json.RawMessage(b)
}

func (t *Task) GetData(v any) error {
	return common.Unmarshal(t.Data, &v)
}

type Properties struct {
	Input             string `json:"input"`
	UpstreamModelName string `json:"upstream_model_name,omitempty"`
	OriginModelName   string `json:"origin_model_name,omitempty"`
}

func (m *Properties) Scan(val any) error {
	bytesValue := jsonScanBytes(val)
	if len(bytesValue) == 0 {
		*m = Properties{}
		return nil
	}
	return common.Unmarshal(bytesValue, m)
}

func (m Properties) Value() (driver.Value, error) {
	if m == (Properties{}) {
		return nil, nil
	}
	// 必须返回 string 而非 []byte:PG simple protocol 下 []byte 按 bytea 编码,
	// 写 json 列会触发 SQLSTATE 22P02。
	b, err := common.Marshal(m)
	if err != nil {
		return nil, err
	}
	return string(b), nil
}

type TaskPrivateData struct {
	Key               string `json:"key,omitempty"`
	UpstreamTaskID    string `json:"upstream_task_id,omitempty"`    // 上游真实 task ID
	ResultURL         string `json:"result_url,omitempty"`          // 任务成功后的结果 URL（视频地址等）
	ResultStorageKind string `json:"result_storage_kind,omitempty"` // 成品缓存后端（当前为 s3，可兼容 R2）
	ResultStorageKey  string `json:"result_storage_key,omitempty"`  // 成品缓存对象键
	ResultMimeType    string `json:"result_mime_type,omitempty"`    // 成品 MIME 类型
	// Execution records safe, immutable request provenance. It lives next to
	// other private task state so public task DTOs cannot expose it by accident.
	Execution *TaskExecutionSnapshot `json:"execution,omitempty"`
	// 计费上下文：用于异步退款/差额结算（轮询阶段读取）
	BillingSource   string              `json:"billing_source,omitempty"`  // "wallet" 或 "subscription"
	SubscriptionId  int                 `json:"subscription_id,omitempty"` // 订阅 ID，用于订阅退款
	TokenId         int                 `json:"token_id,omitempty"`        // 令牌 ID，用于令牌额度退款
	NodeName        string              `json:"node_name,omitempty"`       // 发起任务的节点名，轮询结算阶段据此归属日志而非最后查询节点
	CallbackEnabled bool                `json:"callback_enabled,omitempty"`
	BillingContext  *TaskBillingContext `json:"billing_context,omitempty"` // 计费参数快照（用于轮询阶段重新计算）
	// ResponsesBackground records that the openai_responses create request
	// asked for background:true. Every task is durable and survives client
	// disconnect regardless; this only echoes the protocol-level request
	// attribute back on retrieval snapshots.
	ResponsesBackground bool `json:"responses_background,omitempty"`
	// PluginState is plugin-owned cross-round data. Unlike Task.Data it is
	// only replaced when a hook explicitly returns state.
	PluginState json.RawMessage `json:"plugin_state,omitempty"`
	// PollFailures counts consecutive unrecognized or transient poll outcomes.
	PollFailures int `json:"poll_failures,omitempty"`
	// ResultDiscarded marks an immediate terminal result whose submit route
	// declared retainResult: false. The upstream snapshot was never written
	// and every retrieval surface treats the task as not found. The zero
	// value keeps historical rows retained and retrievable.
	ResultDiscarded bool `json:"result_discarded,omitempty"`
}

type TaskExecutionSnapshot struct {
	RequestID   string              `json:"request_id,omitempty"`
	RequestPath string              `json:"request_path,omitempty"`
	TaskPlugin  *TaskPluginSnapshot `json:"task_plugin,omitempty"`
}

// TaskPluginSnapshot contains credential-free identity only. Plugin source,
// request/response payloads, and channel secrets must never be added here.
type TaskPluginSnapshot struct {
	Key        string                    `json:"key"`
	Name       string                    `json:"name"`
	Version    string                    `json:"version"`
	Author     *TaskPluginAuthorSnapshot `json:"author,omitempty"`
	APIVersion int                       `json:"api_version"`
	Generation uint64                    `json:"generation"`
}

type TaskPluginAuthorSnapshot struct {
	Name string `json:"name"`
	URL  string `json:"url,omitempty"`
}

// TaskBillingContext 记录任务提交时的计费参数，以便轮询阶段可以重新计算额度。
type TaskBillingContext struct {
	ModelPrice      float64                      `json:"model_price,omitempty"`       // 模型单价
	GroupRatio      float64                      `json:"group_ratio,omitempty"`       // 分组倍率
	ModelRatio      float64                      `json:"model_ratio,omitempty"`       // 模型倍率
	OtherRatios     map[string]float64           `json:"other_ratios,omitempty"`      // 附加倍率（时长、分辨率等）
	OriginModelName string                       `json:"origin_model_name,omitempty"` // 模型名称，必须为OriginModelName
	BillingUnit     string                       `json:"billing_unit,omitempty"`      // 固定价格单位：request / second
	PerCallBilling  bool                         `json:"per_call_billing,omitempty"`  // 按次计费：跳过轮询阶段的差额结算
	TieredSnapshot  *billingexpr.BillingSnapshot `json:"tiered_snapshot,omitempty"`
}

// ResultRetrievable reports whether retrieval surfaces (native query routes,
// protocol retrieve endpoints, artifact projection) may serve this task.
func (t *Task) ResultRetrievable() bool {
	return !t.PrivateData.ResultDiscarded
}

// GetUpstreamTaskID 获取上游真实 task ID（用于与 provider 通信）
// 旧数据没有 UpstreamTaskID 时，TaskID 本身就是上游 ID
func (t *Task) GetUpstreamTaskID() string {
	if t.PrivateData.UpstreamTaskID != "" {
		return t.PrivateData.UpstreamTaskID
	}
	return t.TaskID
}

// GetResultURL 获取任务结果 URL（视频地址等）
// 新数据存在 PrivateData.ResultURL 中；旧数据回退到 FailReason（历史兼容）
func (t *Task) GetResultURL() string {
	if t.PrivateData.ResultURL != "" {
		return t.PrivateData.ResultURL
	}
	return t.FailReason
}

// GenerateTaskID 生成对外暴露的 task_xxxx 格式 ID
func GenerateTaskID() string {
	key, _ := common.GenerateRandomCharsKey(32)
	return "task_" + key
}

func (p *TaskPrivateData) Scan(val any) error {
	bytesValue := jsonScanBytes(val)
	if len(bytesValue) == 0 {
		return nil
	}
	return common.Unmarshal(bytesValue, p)
}

func (p TaskPrivateData) Value() (driver.Value, error) {
	if p.Key == "" && p.UpstreamTaskID == "" && p.ResultURL == "" &&
		p.Execution == nil && p.BillingSource == "" && p.SubscriptionId == 0 &&
		p.TokenId == 0 && p.NodeName == "" && p.BillingContext == nil &&
		!p.ResponsesBackground && len(p.PluginState) == 0 && p.PollFailures == 0 &&
		!p.ResultDiscarded {
		return nil, nil
	}
	// 同 Properties.Value:string 避免 PG simple protocol 的 bytea 编码。
	b, err := common.Marshal(p)
	if err != nil {
		return nil, err
	}
	return string(b), nil
}

// SyncTaskQueryParams 用于包含所有搜索条件的结构体，可以根据需求添加更多字段
type SyncTaskQueryParams struct {
	Platform       constant.TaskPlatform
	ChannelID      string
	TaskID         string
	UserID         string
	Action         string
	Status         string
	StartTimestamp int64
	EndTimestamp   int64
	UserIDs        []int
	// ModelName matches exactly, or as a LIKE pattern when it contains %.
	ModelName string
	// IDs restricts the result to these rows; set (possibly empty) when a
	// task ID search was resolved to rows by the caller.
	IDs []int64
}

func InitTask(platform constant.TaskPlatform, relayInfo *commonRelay.RelayInfo) *Task {
	properties := Properties{}
	privateData := TaskPrivateData{}
	if relayInfo != nil && relayInfo.ChannelMeta != nil {
		// A New API channel may rotate between several gateway tokens, so the
		// task keeps the key that submitted it and polls with the same identity.
		if relayInfo.ChannelMeta.ChannelType == constant.ChannelTypeGemini ||
			relayInfo.ChannelMeta.ChannelType == constant.ChannelTypeVertexAi ||
			relayInfo.ChannelMeta.ChannelType == constant.ChannelTypeSub2API ||

			relayInfo.ChannelMeta.ChannelType == constant.ChannelTypeNewAPI {
			privateData.Key = relayInfo.ChannelMeta.ApiKey
		}
		if relayInfo.UpstreamModelName != "" {
			properties.UpstreamModelName = relayInfo.UpstreamModelName
		}
		if relayInfo.OriginModelName != "" {
			properties.OriginModelName = relayInfo.OriginModelName
		}
	}

	// 使用预生成的公开 ID（如果有），否则新生成
	taskID := ""
	if relayInfo.TaskRelayInfo != nil && relayInfo.TaskRelayInfo.PublicTaskID != "" {
		taskID = relayInfo.TaskRelayInfo.PublicTaskID
	} else {
		taskID = GenerateTaskID()
	}

	t := &Task{
		TaskID:      taskID,
		UserId:      relayInfo.UserId,
		Group:       relayInfo.UsingGroup,
		SubmitTime:  time.Now().Unix(),
		Status:      TaskStatusNotStart,
		Progress:    "0%",
		ChannelId:   relayInfo.ChannelId,
		Platform:    platform,
		Properties:  properties,
		PrivateData: privateData,
		ModelName:   taskModelName(properties),
	}
	return t
}

func taskModelName(properties Properties) string {
	if properties.OriginModelName != "" {
		return properties.OriginModelName
	}
	return properties.UpstreamModelName
}

// applyTaskSearchFilters adds the model-name and resolved task-ID filters
// shared by the task list and count queries.
func applyTaskSearchFilters(query *gorm.DB, queryParams SyncTaskQueryParams) (*gorm.DB, error) {
	if queryParams.IDs != nil {
		query = query.Where("id IN ?", append([]int64{0}, queryParams.IDs...))
	}
	modelName := strings.TrimSpace(queryParams.ModelName)
	if modelName == "" {
		return query, nil
	}
	if !strings.Contains(modelName, "%") {
		return query.Where("model_name = ?", modelName), nil
	}
	pattern, err := sanitizeLikePattern(modelName)
	if err != nil {
		return nil, err
	}
	return query.Where("model_name LIKE ? ESCAPE '!'", pattern), nil
}

// FindTaskRowIDsByTaskID returns the rows whose task_id equals taskID; userId
// 0 searches every user's tasks.
func FindTaskRowIDsByTaskID(taskID string, userId int) ([]int64, error) {
	query := DB.Model(&Task{}).Where("task_id = ?", strings.TrimSpace(taskID))
	if userId > 0 {
		query = query.Where("user_id = ?", userId)
	}
	ids := []int64{}
	err := query.Limit(200).Pluck("id", &ids).Error
	return ids, err
}

// FindTaskSearchCandidates returns the newest tasks whose task_id equals the
// keyword or whose stored upstream payload contains it, for the caller to
// confirm against the official task ID the viewer would see. userId 0 searches
// every user's tasks.
func FindTaskSearchCandidates(keyword string, userId int, limit int) ([]*Task, error) {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" || len(keyword) > 191 {
		return nil, nil
	}
	escaped := strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(keyword)
	pattern := "%" + escaped + "%"
	// MySQL compares a JSON column as text; PostgreSQL json and SQLite blobs
	// must be cast first.
	dataCol, privateCol := "CAST(data AS TEXT)", "CAST(private_data AS TEXT)"
	if common.UsingMainDatabase(common.DatabaseTypeMySQL) {
		dataCol, privateCol = "data", "private_data"
	}
	query := DB.Where("task_id = ? OR "+dataCol+" LIKE ? ESCAPE '!' OR "+privateCol+" LIKE ? ESCAPE '!'", keyword, pattern, pattern)
	if userId > 0 {
		query = query.Where("user_id = ?", userId)
	}
	var tasks []*Task
	err := query.Order("id desc").Limit(limit).Find(&tasks).Error
	return tasks, err
}

// FindTaskUserIDsByUsername resolves a username search (exact, or a LIKE
// pattern when it contains %) to user IDs, including deleted users.
func FindTaskUserIDsByUsername(username string) ([]int, error) {
	username = strings.TrimSpace(username)
	query := DB.Unscoped().Model(&User{})
	if strings.Contains(username, "%") {
		pattern, err := sanitizeLikePattern(username)
		if err != nil {
			return nil, err
		}
		query = query.Where("username LIKE ? ESCAPE '!'", pattern)
	} else {
		query = query.Where("username = ?", username)
	}
	ids := []int{}
	err := query.Limit(1000).Pluck("id", &ids).Error
	return ids, err
}

// backfillTaskModelNames copies the requested model out of the properties
// JSON for tasks created before the model_name column existed. Rows are
// grouped by model so each batch issues one UPDATE per model.
func backfillTaskModelNames() error {
	lastID := int64(0)
	for {
		var tasks []*Task
		if err := DB.Select("id", "properties").Where("id > ? AND (model_name = '' OR model_name IS NULL)", lastID).Order("id").Limit(500).Find(&tasks).Error; err != nil {
			return err
		}
		if len(tasks) == 0 {
			return nil
		}
		byModel := map[string][]int64{}
		for _, task := range tasks {
			lastID = task.ID
			if name := taskModelName(task.Properties); name != "" && len(name) <= 191 {
				byModel[name] = append(byModel[name], task.ID)
			}
		}
		for name, ids := range byModel {
			if err := DB.Model(&Task{}).Where("id IN ?", ids).Update("model_name", name).Error; err != nil {
				return err
			}
		}
	}
}

func TaskGetAllUserTask(userId int, startIdx int, num int, queryParams SyncTaskQueryParams) []*Task {
	var tasks []*Task
	var err error

	// 初始化查询构建器
	query := DB.Where("user_id = ?", userId)

	if queryParams.TaskID != "" {
		query = query.Where("task_id = ?", queryParams.TaskID)
	}
	if queryParams.Action != "" {
		query = query.Where("action = ?", queryParams.Action)
	}
	if queryParams.Status != "" {
		query = query.Where("status = ?", queryParams.Status)
	}
	if queryParams.Platform != "" {
		query = query.Where("platform = ?", queryParams.Platform)
	}
	if queryParams.StartTimestamp != 0 {
		// 假设您已将前端传来的时间戳转换为数据库所需的时间格式，并处理了时间戳的验证和解析
		query = query.Where("submit_time >= ?", queryParams.StartTimestamp)
	}
	if queryParams.EndTimestamp != 0 {
		query = query.Where("submit_time <= ?", queryParams.EndTimestamp)
	}

	if query, err = applyTaskSearchFilters(query, queryParams); err != nil {
		return nil
	}

	// 获取数据
	// Task lists never render the persisted upstream snapshot; the dashboard
	// loads media through the artifacts endpoint instead.
	err = query.Omit("channel_id", "data").Order("id desc").Limit(num).Offset(startIdx).Find(&tasks).Error
	if err != nil {
		return nil
	}
	if err = hydrateTaskListData(tasks); err != nil {
		return nil
	}

	return tasks
}

func TaskGetAllTasks(startIdx int, num int, queryParams SyncTaskQueryParams) []*Task {
	var tasks []*Task
	var err error

	// 初始化查询构建器
	query := DB

	// 添加过滤条件
	if queryParams.ChannelID != "" {
		query = query.Where("channel_id = ?", queryParams.ChannelID)
	}
	if queryParams.Platform != "" {
		query = query.Where("platform = ?", queryParams.Platform)
	}
	if queryParams.UserID != "" {
		query = query.Where("user_id = ?", queryParams.UserID)
	}
	if len(queryParams.UserIDs) != 0 {
		query = query.Where("user_id in (?)", queryParams.UserIDs)
	}
	if queryParams.TaskID != "" {
		query = query.Where("task_id = ?", queryParams.TaskID)
	}
	if queryParams.Action != "" {
		query = query.Where("action = ?", queryParams.Action)
	}
	if queryParams.Status != "" {
		query = query.Where("status = ?", queryParams.Status)
	}
	if queryParams.StartTimestamp != 0 {
		query = query.Where("submit_time >= ?", queryParams.StartTimestamp)
	}
	if queryParams.EndTimestamp != 0 {
		query = query.Where("submit_time <= ?", queryParams.EndTimestamp)
	}

	if query, err = applyTaskSearchFilters(query, queryParams); err != nil {
		return nil
	}

	// 获取数据
	err = query.Omit("data").Order("id desc").Limit(num).Offset(startIdx).Find(&tasks).Error
	if err != nil {
		return nil
	}
	if err = hydrateTaskListData(tasks); err != nil {
		return nil
	}

	return tasks
}

// hydrateTaskListData restores the response data required by Suno audio
// previews without loading large video-provider payloads into list responses.
func hydrateTaskListData(tasks []*Task) error {
	return HydrateTaskData(tasks, func(task *Task) bool { return task.Platform == constant.TaskPlatformSuno })
}

// HydrateTaskData loads the persisted snapshot, in one query, for the listed
// tasks that need it and were fetched without it.
func HydrateTaskData(tasks []*Task, needs func(*Task) bool) error {
	ids := make([]int64, 0)
	for _, task := range tasks {
		if task != nil && len(task.Data) == 0 && needs(task) {
			ids = append(ids, task.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}

	var rows []struct {
		ID   int64
		Data json.RawMessage
	}
	if err := DB.Model(&Task{}).
		Select("id", "data").
		Where("id IN ?", ids).
		Find(&rows).Error; err != nil {
		return err
	}

	dataByID := make(map[int64]json.RawMessage, len(rows))
	for _, row := range rows {
		dataByID[row.ID] = row.Data
	}
	for _, task := range tasks {
		if data, ok := dataByID[task.ID]; ok {
			task.Data = data
		}
	}
	return nil
}

// unfinishedTasks keeps tasks whose status is neither FAILURE nor SUCCESS.
// It writes the condition as the ranges around the two terminal statuses
// (FAILURE sorts before SUCCESS), so the database reads only unfinished rows
// from the status index instead of scanning every finished task.
func unfinishedTasks(tx *gorm.DB) *gorm.DB {
	return tx.Where("status < ? OR (status > ? AND status < ?) OR status > ?",
		TaskStatusFailure, TaskStatusFailure, TaskStatusSuccess, TaskStatusSuccess)
}

func GetTimedOutUnfinishedTasks(cutoffUnix int64, limit int) []*Task {
	var tasks []*Task
	err := DB.Scopes(unfinishedTasks).
		Where("submit_time < ?", cutoffUnix).
		Order("submit_time").
		Limit(limit).
		Find(&tasks).Error
	if err != nil {
		return nil
	}
	return tasks
}

func GetAllUnFinishSyncTasks(limit int) []*Task {
	var tasks []*Task
	var err error
	// Upstream progress can reach 100% before the task enters a terminal state.
	err = DB.Scopes(unfinishedTasks).Limit(limit).Order("id").Find(&tasks).Error
	if err != nil {
		return nil
	}
	return tasks
}

// HasUnfinishedSyncTasks reports whether at least one async (Suno/video) task is
// still in progress. It is a cheap existence check (LIMIT 1) used to decide
// whether the async_task_poll system task needs to run; when no task is pending
// the scheduler skips creating a row entirely.
func HasUnfinishedSyncTasks() bool {
	var id int64
	err := DB.Model(&Task{}).
		Scopes(unfinishedTasks).
		Limit(1).
		Pluck("id", &id).Error
	return err == nil && id != 0
}

func GetByOnlyTaskId(taskId string) (*Task, bool, error) {
	if taskId == "" {
		return nil, false, nil
	}
	var task *Task
	var err error
	err = DB.Where("task_id = ?", taskId).First(&task).Error
	exist, err := RecordExist(err)
	if err != nil {
		return nil, false, err
	}
	return task, exist, err
}

// GetUniqueByOnlyTaskId resolves a public task identifier only when exactly one
// row owns it. Historical task identifiers were not globally unique, so
// capability-based reads must fail closed instead of selecting an arbitrary
// tenant's row.
func GetUniqueByOnlyTaskId(taskId string) (*Task, bool, error) {
	if taskId == "" {
		return nil, false, nil
	}
	var tasks []*Task
	if err := DB.Where("task_id = ?", taskId).Order("id").Limit(2).Find(&tasks).Error; err != nil {
		return nil, false, err
	}
	if len(tasks) != 1 {
		return nil, false, nil
	}
	return tasks[0], true, nil
}

func GetByTaskId(userId int, taskId string) (*Task, bool, error) {
	if taskId == "" {
		return nil, false, nil
	}
	var task *Task
	var err error
	err = DB.Where("user_id = ? and task_id = ?", userId, taskId).
		First(&task).Error
	exist, err := RecordExist(err)
	if err != nil {
		return nil, false, err
	}
	return task, exist, err
}

func GetByTaskIdsForPlatforms(userID int, platforms []constant.TaskPlatform, taskIDs []string) ([]*Task, error) {
	if len(platforms) == 0 || len(taskIDs) == 0 {
		return nil, nil
	}
	var tasks []*Task
	err := DB.
		Where("user_id = ? AND platform IN ? AND task_id IN ?", userID, platforms, taskIDs).
		Find(&tasks).Error
	if err != nil {
		return nil, err
	}
	return tasks, nil
}

// GetTaskForProtocolObservation reloads one public task through the ownership
// boundary used by long-lived plugin protocol observers. A missing task,
// foreign user, and wrong plugin platform are deliberately indistinguishable.
func GetTaskForProtocolObservation(ctx context.Context, userID int, platform constant.TaskPlatform, taskID string) (*Task, bool, error) {
	if taskID == "" {
		return nil, false, nil
	}
	var task Task
	err := DB.WithContext(ctx).
		Where("user_id = ? AND platform = ? AND task_id = ?", userID, platform, taskID).
		First(&task).Error
	exists, err := RecordExist(err)
	if err != nil || !exists {
		return nil, exists, err
	}
	return &task, true, nil
}

func (Task *Task) Insert() error {
	return Task.InsertWithContext(context.Background())
}

// InsertWithContext creates the row. omitColumns are left out of the INSERT
// (for example "data" when the submit route discards the upstream snapshot)
// while the in-memory task keeps its values for presentation.
func (Task *Task) InsertWithContext(ctx context.Context, omitColumns ...string) error {
	tx := DB.WithContext(ctx)
	if len(omitColumns) > 0 {
		tx = tx.Omit(omitColumns...)
	}
	return tx.Create(Task).Error
}

func (Task *Task) InsertWithCallback(callbackURL string) error {
	return Task.InsertWithCallbackContext(context.Background(), callbackURL)
}

func (Task *Task) InsertWithCallbackContext(ctx context.Context, callbackURL string, omitColumns ...string) error {
	callbackURL = strings.TrimSpace(callbackURL)
	if callbackURL == "" {
		return Task.InsertWithContext(ctx, omitColumns...)
	}
	Task.PrivateData.CallbackEnabled = true
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Omit(omitColumns...).Create(Task).Error; err != nil {
			return err
		}
		_, err := EnqueueTaskCallbackTx(tx, Task, callbackURL)
		return err
	})
}

type taskSnapshot struct {
	Status            TaskStatus
	Progress          string
	StartTime         int64
	FinishTime        int64
	FailReason        string
	ResultURL         string
	ResultStorageKind string
	ResultStorageKey  string
	ResultMimeType    string
	Data              json.RawMessage
	PluginState       json.RawMessage
	PollFailures      int
}

// TaskSnapshot lets callers outside this package hold a snapshot, for example
// while a finished task waits for its video transfer before the terminal CAS.
type TaskSnapshot = taskSnapshot

func (s taskSnapshot) Equal(other taskSnapshot) bool {
	return s.Status == other.Status &&
		s.Progress == other.Progress &&
		s.StartTime == other.StartTime &&
		s.FinishTime == other.FinishTime &&
		s.FailReason == other.FailReason &&
		s.ResultURL == other.ResultURL &&
		s.ResultStorageKind == other.ResultStorageKind &&
		s.ResultStorageKey == other.ResultStorageKey &&
		s.ResultMimeType == other.ResultMimeType &&
		bytes.Equal(s.Data, other.Data) &&
		bytes.Equal(s.PluginState, other.PluginState) &&
		s.PollFailures == other.PollFailures
}

func (t *Task) Snapshot() taskSnapshot {
	return taskSnapshot{
		Status:            t.Status,
		Progress:          t.Progress,
		StartTime:         t.StartTime,
		FinishTime:        t.FinishTime,
		FailReason:        t.FailReason,
		ResultURL:         t.PrivateData.ResultURL,
		ResultStorageKind: t.PrivateData.ResultStorageKind,
		ResultStorageKey:  t.PrivateData.ResultStorageKey,
		ResultMimeType:    t.PrivateData.ResultMimeType,
		Data:              t.Data,
		PluginState:       t.PrivateData.PluginState,
		PollFailures:      t.PrivateData.PollFailures,
	}
}

func (Task *Task) Update() error {
	var err error
	err = DB.Save(Task).Error
	return err
}

func (t *Task) UpdateQuota() error {
	return DB.Model(t).Update("quota", t.Quota).Error
}

// UpdateBillingSnapshot persists private data after completion settlement has
// written measured usage, tier and tool charges back into the billing
// snapshot. Settlement runs right after the terminal transition, before later
// private-data writers such as result caching load the task.
func (t *Task) UpdateBillingSnapshot() error {
	return DB.Model(t).Select("private_data").Updates(t).Error
}

// UpdateResultLocation persists only video-result metadata for an already
// completed task. It is used when a historical result is normalized or cached
// on first preview without risking unrelated task or billing fields.
func (t *Task) UpdateResultLocation() (bool, error) {
	result := DB.Model(t).
		Where("status = ?", TaskStatusSuccess).
		Select("private_data").
		Updates(t)
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected > 0, nil
}

// UpdateWithStatus performs a conditional UPDATE guarded by fromStatus (CAS).
// Returns (true, nil) if this caller won the update, (false, nil) if
// another process already moved the task out of fromStatus. MySQL commonly
// reports changed rows rather than matched rows, so a same-value no-op update
// can also return false even when the status predicate still matched.
//
// Uses Model().Select("*").Updates() instead of Save() because GORM's Save
// falls back to INSERT ON CONFLICT when the WHERE-guarded UPDATE matches
// zero rows, which silently bypasses the CAS guard.
func (t *Task) UpdateWithStatus(fromStatus TaskStatus) (bool, error) {
	result := DB.Model(t).Where("status = ?", fromStatus).Select("*").Updates(t)
	if result.Error != nil {
		return false, result.Error
	}
	if result.RowsAffected > 0 {
		SyncTaskSearchTerms(t)
	}
	return result.RowsAffected > 0, nil
}

// TaskBulkUpdateByID performs an unconditional bulk UPDATE by primary key IDs.
// WARNING: This function has NO CAS (Compare-And-Swap) guard — it will overwrite
// any concurrent status changes. DO NOT use in billing/quota lifecycle flows
// (e.g., timeout, success, failure transitions that trigger refunds or settlements).
// For status transitions that involve billing, use Task.UpdateWithStatus() instead.
func TaskBulkUpdateByID(ids []int64, params map[string]any) error {
	if len(ids) == 0 {
		return nil
	}
	return DB.Model(&Task{}).
		Where("id in (?)", ids).
		Updates(params).Error
}

type TaskQuotaUsage struct {
	Mode  string  `json:"mode"`
	Count float64 `json:"count"`
}

// TaskCountAllTasks returns total tasks that match the given query params (admin usage)
func TaskCountAllTasks(queryParams SyncTaskQueryParams) int64 {
	var total int64
	query := DB.Model(&Task{})
	if queryParams.ChannelID != "" {
		query = query.Where("channel_id = ?", queryParams.ChannelID)
	}
	if queryParams.Platform != "" {
		query = query.Where("platform = ?", queryParams.Platform)
	}
	if queryParams.UserID != "" {
		query = query.Where("user_id = ?", queryParams.UserID)
	}
	if len(queryParams.UserIDs) != 0 {
		query = query.Where("user_id in (?)", queryParams.UserIDs)
	}
	if queryParams.TaskID != "" {
		query = query.Where("task_id = ?", queryParams.TaskID)
	}
	if queryParams.Action != "" {
		query = query.Where("action = ?", queryParams.Action)
	}
	if queryParams.Status != "" {
		query = query.Where("status = ?", queryParams.Status)
	}
	if queryParams.StartTimestamp != 0 {
		query = query.Where("submit_time >= ?", queryParams.StartTimestamp)
	}
	if queryParams.EndTimestamp != 0 {
		query = query.Where("submit_time <= ?", queryParams.EndTimestamp)
	}
	query, err := applyTaskSearchFilters(query, queryParams)
	if err != nil {
		return 0
	}
	_ = query.Count(&total).Error
	return total
}

// TaskCountAllUserTask returns total tasks for given user
func TaskCountAllUserTask(userId int, queryParams SyncTaskQueryParams) int64 {
	var total int64
	query := DB.Model(&Task{}).Where("user_id = ?", userId)
	if queryParams.TaskID != "" {
		query = query.Where("task_id = ?", queryParams.TaskID)
	}
	if queryParams.Action != "" {
		query = query.Where("action = ?", queryParams.Action)
	}
	if queryParams.Status != "" {
		query = query.Where("status = ?", queryParams.Status)
	}
	if queryParams.Platform != "" {
		query = query.Where("platform = ?", queryParams.Platform)
	}
	if queryParams.StartTimestamp != 0 {
		query = query.Where("submit_time >= ?", queryParams.StartTimestamp)
	}
	if queryParams.EndTimestamp != 0 {
		query = query.Where("submit_time <= ?", queryParams.EndTimestamp)
	}
	query, err := applyTaskSearchFilters(query, queryParams)
	if err != nil {
		return 0
	}
	_ = query.Count(&total).Error
	return total
}
func (t *Task) ToOpenAIVideo() *dto.OpenAIVideo {
	openAIVideo := dto.NewOpenAIVideo()
	openAIVideo.ID = t.TaskID
	openAIVideo.Status = t.Status.ToVideoStatus()
	openAIVideo.Model = t.Properties.OriginModelName
	openAIVideo.SetProgressStr(t.Progress)
	openAIVideo.CreatedAt = t.CreatedAt
	if t.Status == TaskStatusSuccess {
		if t.FinishTime != 0 {
			openAIVideo.CompletedAt = t.FinishTime
		} else {
			openAIVideo.CompletedAt = t.UpdatedAt
		}
	}
	return openAIVideo
}
