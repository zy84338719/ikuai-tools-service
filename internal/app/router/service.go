package router

import (
	"context"
	stderrors "errors"
	"strings"

	"github.com/zy84338719/ikuai-tools-service/internal/repo/db/dao"
	"github.com/zy84338719/ikuai-tools-service/internal/repo/db/model"
	"gorm.io/gorm"
)

type CreateRouterReq struct {
	Name     string `json:"name"`
	Mode     string `json:"mode"` // direct | agent (defaults to direct)
	AgentID  string `json:"agent_id"`
	BaseURL  string `json:"base_url"`
	Token    string `json:"token"`
	Username string `json:"username"`
	Password string `json:"password"`
	Insecure *bool  `json:"insecure"`
	Timeout  *int   `json:"timeout"`
	Comment  string `json:"comment"`
}

type UpdateRouterReq struct {
	Mode     string `json:"mode"`
	AgentID  string `json:"agent_id"`
	BaseURL  string `json:"base_url"`
	Token    string `json:"token"`    // empty = keep existing
	Username string `json:"username"`
	Password string `json:"password"` // empty = keep existing
	Insecure *bool  `json:"insecure"`
	Timeout  *int   `json:"timeout"`
	Status   *int8  `json:"status"`
	Comment  string `json:"comment"`
}

type Service struct {
	repo *dao.RouterRepository
}

func NewService() *Service { return &Service{repo: dao.NewRouterRepository()} }

func (s *Service) List(ctx context.Context) ([]*model.RouterResp, error) {
	rs, err := s.repo.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*model.RouterResp, len(rs))
	for i := range rs {
		out[i] = rs[i].ToResp()
	}
	return out, nil
}

func (s *Service) GetByName(ctx context.Context, name string) (*model.RouterResp, error) {
	r, err := s.repo.GetByName(ctx, name)
	if err != nil {
		if stderrors.Is(err, gorm.ErrRecordNotFound) {
			return nil, stderrors.New("router not found")
		}
		return nil, err
	}
	return r.ToResp(), nil
}

func (s *Service) Create(ctx context.Context, req *CreateRouterReq) (*model.RouterResp, error) {
	name := strings.TrimSpace(req.Name)
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode == "" {
		mode = model.RouterModeDirect
	}
	if mode != model.RouterModeDirect && mode != model.RouterModeAgent {
		return nil, stderrors.New("mode must be direct or agent")
	}
	if name == "" {
		return nil, stderrors.New("name is required")
	}
	if mode == model.RouterModeDirect && (strings.TrimSpace(req.BaseURL) == "" || strings.TrimSpace(req.Token) == "") {
		return nil, stderrors.New("base_url and token are required for direct routers")
	}

	m := &model.Router{
		Name:     name,
		Mode:     mode,
		AgentID:  strings.TrimSpace(req.AgentID),
		BaseURL:  strings.TrimSpace(req.BaseURL),
		Username: strings.TrimSpace(req.Username),
		Comment:  req.Comment,
		Status:   1,
	}
	if strings.TrimSpace(req.Token) != "" {
		if err := m.SetPlainToken(req.Token); err != nil {
			return nil, err
		}
	}
	if strings.TrimSpace(req.Password) != "" {
		if err := m.SetPlainPassword(req.Password); err != nil {
			return nil, err
		}
	}
	if req.Insecure != nil {
		m.Insecure = *req.Insecure
	} else {
		m.Insecure = true
	}
	if req.Timeout != nil && *req.Timeout > 0 {
		m.Timeout = *req.Timeout
	} else {
		m.Timeout = 30
	}
	if err := s.repo.Create(ctx, m); err != nil {
		return nil, err
	}
	return m.ToResp(), nil
}

func (s *Service) Update(ctx context.Context, name string, req *UpdateRouterReq) (*model.RouterResp, error) {
	r, err := s.repo.GetByName(ctx, name)
	if err != nil {
		if stderrors.Is(err, gorm.ErrRecordNotFound) {
			return nil, stderrors.New("router not found")
		}
		return nil, err
	}
	if req.Mode != "" {
		r.Mode = strings.ToLower(strings.TrimSpace(req.Mode))
	}
	if req.AgentID != "" {
		r.AgentID = strings.TrimSpace(req.AgentID)
	}
	if req.BaseURL != "" {
		r.BaseURL = strings.TrimSpace(req.BaseURL)
	}
	if strings.TrimSpace(req.Token) != "" {
		if err := r.SetPlainToken(req.Token); err != nil {
			return nil, err
		}
	}
	if req.Username != "" {
		r.Username = strings.TrimSpace(req.Username)
	}
	if strings.TrimSpace(req.Password) != "" {
		if err := r.SetPlainPassword(req.Password); err != nil {
			return nil, err
		}
	}
	if req.Insecure != nil {
		r.Insecure = *req.Insecure
	}
	if req.Timeout != nil && *req.Timeout > 0 {
		r.Timeout = *req.Timeout
	}
	if req.Status != nil {
		r.Status = *req.Status
	}
	if req.Comment != "" {
		r.Comment = req.Comment
	}
	if err := s.repo.Update(ctx, r); err != nil {
		return nil, err
	}
	return r.ToResp(), nil
}

func (s *Service) Delete(ctx context.Context, name string) error {
	r, err := s.repo.GetByName(ctx, name)
	if err != nil {
		if stderrors.Is(err, gorm.ErrRecordNotFound) {
			return stderrors.New("router not found")
		}
		return err
	}
	return s.repo.Delete(ctx, r.ID)
}

// AllForManager returns enabled routers with decrypted tokens so the Registry
// can initialize Direct or Agent managers.
func (s *Service) AllForManager(ctx context.Context) ([]model.Router, error) {
	rs, err := s.repo.ListEnabled(ctx)
	if err != nil {
		return nil, err
	}
	for i := range rs {
		if plain, err := rs[i].PlainToken(); err == nil {
			rs[i].Token = plain
		}
		if pw, err := rs[i].PlainPassword(); err == nil {
			rs[i].Password = pw
		}
	}
	return rs, nil
}
