package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"html/template"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"shiphub/internal/config"
)

type publicDownloadAsset struct {
	ID          int64  `json:"id"`
	FileName    string `json:"file_name"`
	Platform    string `json:"platform"`
	Arch        string `json:"arch"`
	SizeBytes   int64  `json:"size_bytes"`
	SHA256      string `json:"sha256"`
	DownloadURL string `json:"download_url"`
	ExpiresAt   string `json:"expires_at"`
}

type publicDownloadPayload struct {
	AppID       string                `json:"app_id"`
	Name        string                `json:"name"`
	Description string                `json:"description"`
	IconURL     string                `json:"icon_url,omitempty"`
	Version     string                `json:"version"`
	TagName     string                `json:"tag_name"`
	PublishedAt string                `json:"published_at"`
	Changelog   string                `json:"changelog"`
	Assets      []publicDownloadAsset `json:"assets"`
}

func (s *Server) buildPublicDownload(ctx context.Context, app config.App) (publicDownloadPayload, error) {
	out := publicDownloadPayload{
		AppID:       app.ID,
		Name:        app.Name,
		Description: app.Description,
		IconURL:     app.IconURL,
		Assets:      []publicDownloadAsset{},
	}
	var releaseID int64
	var published time.Time
	err := s.DB.Read.QueryRowContext(ctx, `SELECT id, version, tag_name, published_at, changelog
		FROM releases
		WHERE app_id=? AND channel='stable' AND status='active' AND retention_pruned=0
		AND EXISTS(SELECT 1 FROM release_assets a WHERE a.release_id=releases.id
			AND length(a.sha256)=64 AND (a.sync_status<>'failed' OR a.sha512<>''))
		ORDER BY published_at DESC, id DESC LIMIT 1`, app.ID).
		Scan(&releaseID, &out.Version, &out.TagName, &published, &out.Changelog)
	if err != nil {
		return out, err
	}
	out.PublishedAt = published.UTC().Format(time.RFC3339)

	rows, err := s.DB.Read.QueryContext(ctx, `SELECT id, file_name, platform, arch, size_bytes, sha256, source_revision
		FROM release_assets WHERE release_id=? AND length(sha256)=64 AND (sync_status<>'failed' OR sha512<>'') ORDER BY platform, arch, id`, releaseID)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var a publicDownloadAsset
		var rev string
		if err := rows.Scan(&a.ID, &a.FileName, &a.Platform, &a.Arch, &a.SizeBytes, &a.SHA256, &rev); err != nil {
			return out, err
		}
		link, exp := s.Updates.Link("release", a.ID, rev)
		a.DownloadURL = link
		a.ExpiresAt = exp.UTC().Format(time.RFC3339)
		out.Assets = append(out.Assets, a)
	}
	return out, rows.Err()
}

func (s *Server) publicDownloadInfo(c *gin.Context) {
	app, ok := s.app(c, true, func(m *config.Modules) bool { return m.Updates })
	if !ok {
		return
	}
	data, err := s.buildPublicDownload(c.Request.Context(), app)
	if err != nil {
		fail(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	Success(c, http.StatusOK, data)
}

func (s *Server) publicDownloadPage(c *gin.Context) {
	app, ok := s.app(c, true, func(m *config.Modules) bool { return m.Updates })
	if !ok {
		return
	}
	data, err := s.buildPublicDownload(c.Request.Context(), app)
	if err != nil {
		if err == sql.ErrNoRows {
			c.Data(http.StatusNotFound, "text/html; charset=utf-8", []byte("<!doctype html><meta charset=utf-8><title>暂无可用版本</title><body style='font-family:system-ui;background:#0b0f19;color:#e5e7eb;display:grid;place-items:center;min-height:100vh'><div>暂无已发布的稳定版本</div></body>"))
			return
		}
		fail(c, err)
		return
	}
	jsonBytes, _ := json.Marshal(data)
	var buf bytes.Buffer
	if err := downloadPageTmpl.Execute(&buf, struct {
		Data     publicDownloadPayload
		DataJSON template.JS
	}{Data: data, DataJSON: template.JS(jsonBytes)}); err != nil {
		fail(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.Data(http.StatusOK, "text/html; charset=utf-8", buf.Bytes())
}

var downloadPageTmpl = template.Must(template.New("download").Parse(`<!doctype html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1" />
  <title>{{.Data.Name}} v{{.Data.Version}} — 官方下载</title>
  <style>
    :root { color-scheme: dark; --bg:#090d16; --card:#111827; --border:#1f2937; --text:#f3f4f6; --muted:#9ca3af; --accent:#6366f1; --cyan:#06b6d4; }
    * { box-sizing: border-box; }
    body { margin:0; font-family: -apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,sans-serif; background: radial-gradient(circle at top, #172036, var(--bg) 55%); color: var(--text); min-height: 100vh; padding: 32px 16px; }
    .wrap { max-width: 780px; margin: 0 auto; display: flex; flex-direction: column; gap: 20px; }
    .card { background: rgba(17,24,39,.88); border: 1px solid var(--border); border-radius: 16px; padding: 24px; backdrop-filter: blur(8px); }
    .hero { display: flex; gap: 18px; align-items: center; flex-wrap: wrap; }
    .icon { width: 64px; height: 64px; border-radius: 14px; background: linear-gradient(135deg, var(--accent), var(--cyan)); display: grid; place-items: center; font-size: 28px; font-weight: 700; overflow: hidden; flex-shrink: 0; }
    .icon img { width: 100%; height: 100%; object-fit: cover; }
    h1 { margin: 0; font-size: 24px; }
    .meta { color: var(--muted); font-size: 13px; margin-top: 6px; display: flex; gap: 10px; flex-wrap: wrap; align-items: center; }
    .pill { display: inline-block; padding: 2px 10px; border-radius: 999px; font-size: 12px; background: rgba(99,102,241,.18); color: #a5b4fc; border: 1px solid rgba(99,102,241,.35); font-family: ui-monospace,monospace; }
    .primary-btn { display: inline-flex; align-items: center; justify-content: center; gap: 8px; background: linear-gradient(135deg, var(--accent), #4f46e5); color: #fff; text-decoration: none; font-weight: 600; padding: 12px 22px; border-radius: 10px; font-size: 15px; transition: opacity .15s; }
    .primary-btn:hover { opacity: .92; }
    .row { display: flex; align-items: center; justify-content: space-between; gap: 12px; padding: 12px 0; border-top: 1px solid var(--border); flex-wrap: wrap; }
    .row:first-of-type { border-top: none; }
    .mono { font-family: ui-monospace,SFMono-Regular,Menlo,monospace; font-size: 12px; color: var(--muted); word-break: break-all; }
    .btn-sm { background: #1f2937; color: var(--text); border: 1px solid #374151; border-radius: 8px; padding: 6px 12px; font-size: 12px; text-decoration: none; cursor: pointer; }
    .btn-sm:hover { border-color: var(--accent); }
    pre { margin: 0; white-space: pre-wrap; font-size: 13px; line-height: 1.6; color: #d1d5db; font-family: inherit; }
  </style>
</head>
<body>
  <div class="wrap">
    <div class="card">
      <div class="hero">
        <div class="icon">{{if .Data.IconURL}}<img src="{{.Data.IconURL}}" alt="" />{{else}}S{{end}}</div>
        <div style="flex:1;min-width:200px">
          <h1>{{.Data.Name}}</h1>
          {{if .Data.Description}}<div style="color:var(--muted);font-size:14px;margin-top:4px">{{.Data.Description}}</div>{{end}}
          <div class="meta">
            <span class="pill">v{{.Data.Version}}</span>
            <span id="pub-time"></span>
          </div>
        </div>
      </div>
      <div id="recommended" style="margin-top:20px;display:none"></div>
    </div>

    {{if .Data.Changelog}}
    <div class="card">
      <div style="font-weight:600;font-size:14px;margin-bottom:10px">更新日志</div>
      <pre>{{.Data.Changelog}}</pre>
    </div>
    {{end}}

    <div class="card">
      <div style="font-weight:600;font-size:14px;margin-bottom:8px">全部平台安装包</div>
      <div id="asset-list"></div>
      <div id="download-message" role="status" aria-live="polite"></div>
    </div>
  </div>
  <script>
    const DATA = {{.DataJSON}};
    const fmtSize = (n) => {
      const units = ['B','KB','MB','GB']; let i = 0, v = n;
      while (v >= 1024 && i < units.length - 1) { v /= 1024; i++; }
      return v.toFixed(i ? 1 : 0) + ' ' + units[i];
    };
    const pub = document.getElementById('pub-time');
    if (DATA.published_at) pub.textContent = '发布于 ' + new Date(DATA.published_at).toLocaleString();
    const message = document.getElementById('download-message');
    function bindDownload(link, asset) {
      link.addEventListener('click', async (event) => {
        if (Date.parse(asset.expires_at) > Date.now() + 60000 && link.getAttribute('href') === asset.download_url) return;
        event.preventDefault();
        if (link.hasAttribute('aria-busy')) return;
        link.setAttribute('aria-busy', 'true');
        message.textContent = '正在获取下载链接…';
        try {
          const reply = await fetch('/api/v1/apps/' + encodeURIComponent(DATA.app_id) + '/download-info', {cache: 'no-store'});
          if (!reply.ok) throw new Error();
          const fresh = (await reply.json()).data;
          const next = fresh.assets.find(a => a.id === asset.id && a.sha256 === asset.sha256 && a.file_name === asset.file_name);
          if (!next || !next.download_url || fresh.version !== DATA.version) {
            message.textContent = '安装包已更新，请刷新页面后重新选择。';
            return;
          }
          Object.assign(asset, next);
          link.href = next.download_url;
          message.textContent = '';
          window.location.assign(next.download_url);
        } catch {
          message.textContent = '获取下载链接失败，请稍后重试。';
        } finally {
          link.removeAttribute('aria-busy');
        }
      });
    }

    const ua = navigator.userAgent.toLowerCase();
    let plat = 'windows';
    if (ua.includes('android')) plat = 'android';
    else if (ua.includes('mac os') || ua.includes('macintosh')) plat = 'macos';
    else if (ua.includes('linux')) plat = 'linux';
    const isArm = ua.includes('arm64') || ua.includes('aarch64');

    const match = DATA.assets.find(a => a.platform === plat && (a.arch === (isArm ? 'arm64' : 'x64') || a.arch === 'universal'))
      || DATA.assets.find(a => a.platform === plat) || DATA.assets[0];
    if (match) {
      const rec = document.getElementById('recommended');
      rec.style.display = 'block';
      rec.innerHTML = '<a class="primary-btn" href="' + match.download_url + '">下载 ' + match.file_name + ' (' + fmtSize(match.size_bytes) + ')</a>' +
        '<div class="mono" style="margin-top:8px">已自动识别系统：' + match.platform + '/' + match.arch + ' · SHA256: ' + match.sha256.slice(0,16) + '…</div>';
      bindDownload(rec.querySelector('a'), match);
    }
    const list = document.getElementById('asset-list');
    DATA.assets.forEach(a => {
      const row = document.createElement('div');
      row.className = 'row';
      row.innerHTML = '<div style="flex:1;min-width:220px"><div style="font-weight:600;font-size:13px">' + a.file_name + '</div>' +
        '<div class="mono">' + a.platform + '/' + a.arch + ' · ' + fmtSize(a.size_bytes) + ' · SHA256 ' + a.sha256.slice(0,16) + '…</div></div>' +
        '<div style="display:flex;gap:8px"><button class="btn-sm" type="button">复制 SHA256</button><a class="btn-sm" href="' + a.download_url + '">下载</a></div>';
      const btn = row.querySelector('button');
      bindDownload(row.querySelector('a'), a);
      btn.onclick = () => navigator.clipboard.writeText(a.sha256).then(() => { btn.textContent = '已复制'; setTimeout(() => btn.textContent = '复制 SHA256', 1500); });
      list.appendChild(row);
    });
  </script>
</body>
</html>`))
