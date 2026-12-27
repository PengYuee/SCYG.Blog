package user

import "time"

type userRecord struct {
	// ID 是供本站业务数据引用的稳定用户编号。
	ID string `gorm:"column:id;primaryKey"`
	// IAMIssuer 是核验身份时使用的可信签发方。
	IAMIssuer string `gorm:"column:iam_issuer"`
	// IAMUserID 是该签发方下的主体标识，与 IAMIssuer 共同唯一确定用户关联。
	IAMUserID string `gorm:"column:iam_user_id"`
	// CreatedAt 是本站用户关联的创建时间。
	CreatedAt time.Time `gorm:"column:created_at;autoCreateTime:false"`
	// UpdatedAt 为空表示该关联自创建后尚未更新。
	UpdatedAt *time.Time `gorm:"column:updated_at;autoUpdateTime:false"`
}

// TableName 将身份关联映射到本站用户表。
func (userRecord) TableName() string { return "users" }
