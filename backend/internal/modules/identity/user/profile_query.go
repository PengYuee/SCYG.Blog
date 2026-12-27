package user

import (
	"context"
	"maps"
	"slices"
	"sync"
	"time"

	iam "github.com/PengYuee/SCYG.IAM/sdk/go"
)

const (
	defaultNickname = "博客用户"
	profileTimeout  = 2 * time.Second
)

// Profile 仅包含可公开展示的资料，不参与身份和权限判断。
type Profile struct {
	// Nickname 是公开昵称。
	Nickname string
	// AvatarURL 为空时由页面使用默认头像。
	AvatarURL string
}

type cachedProfile struct {
	profile Profile
	until   time.Time
}

// ProfileQuery 为单一可信签发方批量补充资料。
type ProfileQuery struct {
	client func(context.Context) (*iam.ServiceClient, error)
	users  *Repository
	issuer string
	mu     sync.Mutex
	cache  map[string]cachedProfile
}

// NewProfileQuery 绑定与资料客户端相同的可信签发方，不在启动时读取资料。
func NewProfileQuery(client func(context.Context) (*iam.ServiceClient, error), users *Repository, issuer string) *ProfileQuery {
	return &ProfileQuery{client: client, users: users, issuer: issuer, cache: make(map[string]cachedProfile)}
}

// DisplayLocal 按 Blog 用户 ID 返回展示资料，关联缺失或查询失败时保留占位资料。
func (q *ProfileQuery) DisplayLocal(ctx context.Context, ids []string) map[string]Profile {
	result := make(map[string]Profile, len(ids))
	for _, id := range ids {
		result[id] = Profile{Nickname: defaultNickname}
	}
	if len(result) == 0 {
		return result
	}
	// 本地关联与远端查询共用展示超时；数据库查询结束后才访问 IAM。
	ctx, cancel := context.WithTimeout(ctx, profileTimeout)
	defer cancel()
	subjects, err := q.users.profileSubjects(ctx, q.issuer, slices.Collect(maps.Keys(result)))
	if err != nil {
		return result
	}
	profiles := q.Display(ctx, slices.Collect(maps.Values(subjects)))
	for id, subject := range subjects {
		result[id] = profiles[subject]
	}
	return result
}

// Display 只接收已关联的主体。缺失或暂不可用时使用占位资料，不缓存失败。
func (q *ProfileQuery) Display(ctx context.Context, subjects []string) map[string]Profile {
	result := make(map[string]Profile, len(subjects))
	var missing []string
	now := time.Now()
	q.mu.Lock()
	for _, id := range subjects {
		if _, seen := result[id]; seen {
			continue
		}
		if entry, ok := q.cache[id]; ok && now.Before(entry.until) {
			result[id] = entry.profile
			continue
		}
		result[id] = Profile{Nickname: defaultNickname}
		missing = append(missing, id)
	}
	q.mu.Unlock()
	if len(missing) == 0 {
		return result
	}
	ctx, cancel := context.WithTimeout(ctx, profileTimeout)
	defer cancel()
	client, err := q.client(ctx)
	if err != nil {
		return result
	}
	for batch := range slices.Chunk(missing, 100) {
		profiles, err := client.GetProfiles(ctx, batch)
		if err != nil {
			break
		}
		q.mu.Lock()
		for _, p := range profiles {
			if p.DisplayName == "" {
				continue
			}
			display := Profile{Nickname: p.DisplayName}
			if p.Avatar != nil {
				display.AvatarURL = *p.Avatar
			}
			result[p.UserID] = display
			// 仅限制展示缓存的空间，不引入后台清理任务。
			if len(q.cache) >= 4096 {
				clear(q.cache)
			}
			q.cache[p.UserID] = cachedProfile{profile: display, until: now.Add(15 * time.Minute)}
		}
		q.mu.Unlock()
	}
	return result
}
