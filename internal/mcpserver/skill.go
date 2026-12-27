package mcpserver

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strings"
	"time"

	"github.com/jahrulnr/gosite/pkg/apperror"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The skill has one source, this folder. It reaches an agent in three ways:
// the MCP skills extension, the read_guide tool for clients without it, and
// `gosite skill export` for agents that read skills from files.
//
//go:embed all:skill
var skillFiles embed.FS

const (
	skillsExtension = "io.modelcontextprotocol/skills"
	skillName       = "gosite"
	skillRoot       = "skill/" + skillName
	skillURI        = "skill://" + skillName + "/"
)

type skillFile struct {
	// path is relative to the skill folder, such as references/changes.md.
	path string
	data []byte
}

// skill lists the files, SKILL.md first.
var skill = func() []skillFile {
	var files []skillFile
	err := fs.WalkDir(skillFiles, skillRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := skillFiles.ReadFile(p)
		files = append(files, skillFile{strings.TrimPrefix(p, skillRoot+"/"), data})
		return err
	})
	if err != nil || len(files) == 0 || files[0].path != "SKILL.md" {
		panic(fmt.Sprintf("embedded skill is incomplete: %v", err))
	}
	return files
}()

// frontmatter reads the flat `key: value` header of SKILL.md.
func frontmatter(doc string) map[string]any {
	out := map[string]any{}
	_, rest, _ := strings.Cut(doc, "---\n")
	head, _, _ := strings.Cut(rest, "\n---")
	for _, line := range strings.Split(head, "\n") {
		if k, v, ok := strings.Cut(line, ": "); ok {
			out[k] = v
		}
	}
	return out
}

type skillEntry struct {
	URI         string          `json:"uri"`
	Frontmatter map[string]any  `json:"frontmatter"`
	Resources   []skillResource `json:"resources"`
}

type skillResource struct {
	URI    string `json:"uri"`
	Digest string `json:"digest"`
	Size   int    `json:"size"`
}

func newSkillEntry() skillEntry {
	e := skillEntry{URI: skillURI + "SKILL.md", Frontmatter: frontmatter(string(skill[0].data))}
	for _, f := range skill {
		sum := sha256.Sum256(f.data)
		e.Resources = append(e.Resources, skillResource{skillURI + f.path, "sha256:" + hex.EncodeToString(sum[:]), len(f.data)})
	}
	return e
}

type skillListParams struct {
	mcp.ParamsBase
	Cursor string `json:"cursor,omitempty"`
}

type skillGetParams struct {
	mcp.ParamsBase
	URI string `json:"uri"`
}

type cacheable struct {
	ResultType string `json:"resultType"`
	TTL        int    `json:"ttlMs"`
	Scope      string `json:"cacheScope"`
}

var skillCache = cacheable{ResultType: "complete", TTL: int(time.Hour / time.Millisecond), Scope: "public"}

type skillListResult struct {
	mcp.ResultBase
	cacheable
	Skills []skillEntry `json:"skills"`
}

type skillGetResult struct {
	mcp.ResultBase
	cacheable
	Skill skillEntry `json:"skill"`
}

type guideInput struct {
	Topic string `json:"topic,omitempty" jsonschema:"overview if left out"`
}

func (s *session) addSkill() {
	entry := newSkillEntry()
	topics := []any{"overview"}
	for _, f := range skill {
		s.mcp.AddResource(&mcp.Resource{URI: skillURI + f.path, Name: skillName + "/" + f.path, MIMEType: "text/markdown", Size: int64(len(f.data))},
			func(context.Context, *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
				return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: skillURI + f.path, MIMEType: "text/markdown", Text: string(f.data)}}}, nil
			})
		if f.path != "SKILL.md" {
			topics = append(topics, topicOf(f.path))
		}
	}
	must(mcp.AddReceivingCustomMethod(s.mcp, "skills/list", func(context.Context, *mcp.ServerSession, *skillListParams) (*skillListResult, error) {
		return &skillListResult{cacheable: skillCache, Skills: []skillEntry{entry}}, nil
	}))
	must(mcp.AddReceivingCustomMethod(s.mcp, "skills/get", func(_ context.Context, _ *mcp.ServerSession, p *skillGetParams) (*skillGetResult, error) {
		if p == nil || p.URI != entry.URI {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "no such skill"}
		}
		return &skillGetResult{cacheable: skillCache, Skill: entry}, nil
	}))
	add(s, tool{
		name: "read_guide", title: "Read the gosite guide",
		about: "Step by step help for this server: troubleshooting, making and undoing changes, certificates, and the gosite command line. Skip it when the gosite skill is already loaded.",
		enums: map[string][]any{"topic": topics},
	}, func(_ context.Context, in guideInput) (reply, error) {
		doc, err := SkillFile(in.Topic)
		return reply{data: map[string]string{"guide": orElse(in.Topic, "overview")}, text: doc, own: true}, err
	})
}

func must(err error) {
	if err != nil {
		panic(err) // the method name is a constant
	}
}

func topicOf(p string) string { return strings.TrimSuffix(path.Base(p), ".md") }

// SkillFile returns one file of the skill by topic or path.
func SkillFile(name string) (string, error) {
	var names []string
	for _, f := range skill {
		topic := topicOf(f.path)
		if f.path == "SKILL.md" {
			topic = "overview"
		}
		if name == topic || name == f.path || name == "" && topic == "overview" {
			return string(f.data), nil
		}
		names = append(names, topic)
	}
	return "", apperror.New(apperror.CodeNotFound, "no such topic, there are: "+strings.Join(names, ", "))
}

// ExportSkill writes the skill folder as a tar archive.
func ExportSkill(w io.Writer) error {
	tw := tar.NewWriter(w)
	for _, dir := range []string{skillName + "/", skillName + "/references/"} {
		if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: dir, Mode: 0o755}); err != nil {
			return err
		}
	}
	for _, f := range skill {
		if err := tw.WriteHeader(&tar.Header{Name: skillName + "/" + f.path, Mode: 0o644, Size: int64(len(f.data))}); err != nil {
			return err
		}
		if _, err := tw.Write(f.data); err != nil {
			return err
		}
	}
	return tw.Close()
}

func orElse(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}
