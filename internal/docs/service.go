package docs

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"

	"shiphub/internal/config"
	"shiphub/internal/db"
	"shiphub/internal/github"
)

const MaxDocument = 2 << 20

var ErrInvalid = errors.New("invalid document request")

type Service struct {
	DB     *db.DB
	Config func() *config.Config
	GitHub *github.Client
}

type Project struct {
	ID          string     `json:"project_id"`
	Name        string     `json:"name"`
	Repo        string     `json:"repo"`
	Description string     `json:"description"`
	Platforms   []string   `json:"platforms"`
	Storage     string     `json:"storage,omitempty"`
	DocCount    int        `json:"doc_count"`
	LastSynced  *time.Time `json:"last_synced_at"`
	Files       []File     `json:"files,omitempty"`
	Tree        []Node     `json:"tree,omitempty"`
}

type Node struct {
	Name     string `json:"name"`
	Path     string `json:"path"`
	Type     string `json:"type"`
	Children []Node `json:"children,omitempty"`
}

type File struct {
	Path      string    `json:"path"`
	Title     string    `json:"title"`
	LineCount int       `json:"line_count"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (s *Service) sources() []Project {
	cfg := s.Config()
	out := make([]Project, 0, len(cfg.Apps)+1)
	if cfg.GlobalDocs.Enabled {
		out = append(out, Project{ID: "global", Name: "Global", Repo: cfg.GlobalDocs.Repo,
			Description: "Shared development documents", Platforms: []string{}})
	}
	for _, a := range cfg.Apps {
		if a.Active() && a.Modules.Docs {
			out = append(out, Project{ID: a.ID, Name: a.Name, Repo: a.Repo, Description: a.Description,
				Platforms: a.Platforms, Storage: a.Storage})
		}
	}
	return out
}

func (s *Service) project(id string) (Project, bool) {
	for _, p := range s.sources() {
		if p.ID == id {
			return p, true
		}
	}
	return Project{}, false
}

func (s *Service) Projects(ctx context.Context, files bool) ([]Project, error) {
	result := s.sources()
	for i := range result {
		if err := s.populate(ctx, &result[i], files); err != nil {
			return nil, err
		}
	}
	return result, nil
}

func (s *Service) Overview(ctx context.Context, project string) (Project, error) {
	p, ok := s.project(project)
	if !ok {
		return p, sql.ErrNoRows
	}
	err := s.populate(ctx, &p, true)
	return p, err
}

func (s *Service) populate(ctx context.Context, p *Project, files bool) error {
	if err := s.DB.Read.QueryRowContext(ctx, `SELECT count(*) FROM docs_files WHERE project_id=? AND repo=? COLLATE NOCASE`,
		p.ID, p.Repo).Scan(&p.DocCount); err != nil {
		return err
	}
	err := s.DB.Read.QueryRowContext(ctx, `SELECT synced_at FROM doc_project_sync WHERE project_id=? AND repo=? COLLATE NOCASE`,
		p.ID, p.Repo).Scan(&p.LastSynced)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	if !files {
		return nil
	}
	rows, err := s.DB.Read.QueryContext(ctx, `SELECT path,title,line_count,updated_at FROM docs_files
		WHERE project_id=? AND repo=? COLLATE NOCASE ORDER BY path`, p.ID, p.Repo)
	if err != nil {
		return err
	}
	defer rows.Close()
	p.Files = []File{}
	for rows.Next() {
		var f File
		if err := rows.Scan(&f.Path, &f.Title, &f.LineCount, &f.UpdatedAt); err != nil {
			return err
		}
		p.Files = append(p.Files, f)
	}
	slices.SortStableFunc(p.Files, func(a, b File) int { return priority(a.Path) - priority(b.Path) })
	p.Tree = []Node{}
	for _, f := range p.Files {
		addNode(&p.Tree, strings.Split(f.Path, "/"), "")
	}
	return rows.Err()
}

func addNode(nodes *[]Node, parts []string, prefix string) {
	if len(parts) == 1 {
		*nodes = append(*nodes, Node{Name: parts[0], Path: prefix + parts[0], Type: "file"})
		return
	}
	for i := range *nodes {
		n := &(*nodes)[i]
		if n.Name == parts[0] && n.Type == "directory" {
			addNode(&n.Children, parts[1:], n.Path+"/")
			return
		}
	}
	node := Node{Name: parts[0], Path: prefix + parts[0], Type: "directory"}
	addNode(&node.Children, parts[1:], node.Path+"/")
	*nodes = append(*nodes, node)
}

func priority(path string) int {
	upper := strings.ToUpper(path)
	switch {
	case upper == "README.MD":
		return 0
	case upper == "AGENTS.MD":
		return 1
	case strings.Contains(upper, "PRD") || strings.Contains(upper, "PRODUCT_SPEC"):
		return 2
	case strings.Contains(upper, "TECH_DESIGN"):
		return 3
	}
	return 4
}
