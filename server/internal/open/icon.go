package open

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"net/http"
	"strings"
	"unicode/utf8"

	"golang.org/x/image/draw"

	"im/server/internal/db"
	"im/server/internal/file"
	"im/server/internal/protocol"
)

// 应用图标和选“可发消息的群”（docs/api/http/apps.md）。

const (
	iconSize    = 128       // 保存的边长，像素
	iconMaxSize = 256 << 10 // 上传的大小上限
	iconMaxEdge = 2048      // 上传的边长上限：很小的 PNG 解开后可以占几个 GB
)

// PutIcon 换上图标：从中间裁成正方形，缩放到 128×128，存成 PNG。返回新的地址。
func (s *Service) PutIcon(ctx context.Context, who Actor, id int64, mime string, data []byte) (*protocol.OpenAppIconResponse, error) {
	icon, err := makeIcon(mime, data)
	if err != nil {
		return nil, err
	}
	a, err := s.setIcon(ctx, who, id, icon)
	if err != nil {
		return nil, err
	}
	return &protocol.OpenAppIconResponse{IconURL: a.IconURL}, nil
}

// DeleteIcon 删除图标；本来就没有时什么也不做。
func (s *Service) DeleteIcon(ctx context.Context, who Actor, id int64) error {
	_, err := s.setIcon(ctx, who, id, nil)
	return err
}

func (s *Service) setIcon(ctx context.Context, who Actor, id int64, icon []byte) (*protocol.OpenApp, error) {
	return s.change(ctx, who, id, func(t *Service, a *protocol.OpenApp) (*entry, error) {
		summary := "更换应用 " + a.Name + " 的图标"
		if icon == nil {
			if a.IconURL == "" {
				return nil, nil
			}
			summary = "删除应用 " + a.Name + " 的图标"
		}
		return &entry{action: "open.app.icon_update", summary: summary, detail: map[string]any{"deleted": icon == nil}},
			t.q.SetAppIcon(ctx, db.SetAppIconParams{Icon: sql.NullString{String: string(icon), Valid: icon != nil}, Added: icon != nil, UpdatedAt: s.now(), ID: id})
	})
}

func makeIcon(mime string, data []byte) ([]byte, error) {
	config, decode := png.DecodeConfig, png.Decode
	switch mime {
	case "image/png":
	case "image/jpeg":
		config, decode = jpeg.DecodeConfig, jpeg.Decode
	default:
		return nil, invalidFields(map[string]string{"content_type": "invalid"})
	}
	bad := invalidFields(map[string]string{"body": "invalid_image"})
	cfg, err := config(bytes.NewReader(data))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 {
		return nil, bad
	}
	if max(cfg.Width, cfg.Height) > iconMaxEdge {
		return nil, invalidFields(map[string]string{"body": "size_out_of_range"})
	}
	if file.JPEGScans(data) > file.MaxJPEGScans { // 每次扫描都要走一遍整张图，几百次要算几秒
		return nil, bad
	}
	src, err := decode(bytes.NewReader(data))
	if err != nil {
		return nil, bad
	}
	b := src.Bounds()
	side := min(b.Dx(), b.Dy())
	square := image.Rect(0, 0, side, side).Add(image.Pt(b.Min.X+(b.Dx()-side)/2, b.Min.Y+(b.Dy()-side)/2))
	dst := image.NewRGBA(image.Rect(0, 0, iconSize, iconSize))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, square, draw.Src, nil)
	var out bytes.Buffer
	if err := png.Encode(&out, dst); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// Icon 返回图标（PNG）；停用的应用也有，旧消息还要显示。
func (s *Service) Icon(ctx context.Context, id int64) ([]byte, error) {
	icon, err := s.q.GetAppIcon(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fail(http.StatusNotFound, protocol.CodeNotFound, "没有这个图标", nil)
	}
	return []byte(icon.String), err
}

// GroupOptions 按群名找可以选的群。
func (s *Service) GroupOptions(ctx context.Context, q protocol.OpenGroupOptionsQuery) (*protocol.OpenGroupOptionsResponse, error) {
	fields := map[string]string{}
	if q.Q = strings.TrimSpace(q.Q); q.Q == "" {
		fields["q"] = "required"
	} else if utf8.RuneCountInString(q.Q) > 32 {
		fields["q"] = "too_long"
	}
	if q.Limit == 0 {
		q.Limit = 20
	}
	if q.Limit < 1 || q.Limit > 50 {
		fields["limit"] = "out_of_range"
	}
	if len(fields) > 0 {
		return nil, invalidFields(fields)
	}
	rows, err := s.q.GroupOptions(ctx, db.GroupOptionsParams{Q: q.Q, Limit: int32(q.Limit)}) //nolint:gosec // 不超过 50
	resp := &protocol.OpenGroupOptionsResponse{Items: make([]protocol.OpenGroupOption, len(rows))}
	for i, r := range rows {
		resp.Items[i] = protocol.OpenGroupOption{ID: r.ID, Name: r.Name, MemberCount: int(r.Members)}
	}
	return resp, err
}
