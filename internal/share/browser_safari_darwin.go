//go:build darwin

package share

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// SafariBrowser drives Safari on macOS via AppleScript (osascript).
// Requires Safari Develop -> "Allow JavaScript from Apple Events".
type SafariBrowser struct{}

func StartSafariBrowser() (*SafariBrowser, error) {
	return &SafariBrowser{}, nil
}

func (s *SafariBrowser) Label() string { return "Safari" }

func (s *SafariBrowser) osa(ctx context.Context, script string) (string, error) {
	out, err := exec.CommandContext(ctx, "osascript", "-e", script).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("Safari AppleScript: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

func (s *SafariBrowser) Tabs(ctx context.Context) ([]TabInfo, error) {
	script := `tell application "Safari"
		set out to ""
		repeat with w from 1 to count of windows
			repeat with t from 1 to count of tabs of window w
				set out to out & w & ":" & t & tab & (name of tab t of window w) & tab & (URL of tab t of window w) & linefeed
			end repeat
		end repeat
		return out
	end tell`
	out, err := s.osa(ctx, script)
	if err != nil {
		return nil, err
	}
	var tabs []TabInfo
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 3)
		if len(parts) < 3 {
			continue
		}
		tabs = append(tabs, TabInfo{ID: parts[0], Title: parts[1], URL: parts[2]})
	}
	return tabs, nil
}

func parseSafariTab(tabID string) (int, int) {
	if tabID == "" {
		return 1, 1
	}
	wStr, tStr, ok := strings.Cut(tabID, ":")
	if !ok {
		return 1, 1
	}
	w, err1 := strconv.Atoi(wStr)
	t, err2 := strconv.Atoi(tStr)
	if err1 != nil || err2 != nil || w < 1 || t < 1 {
		return 1, 1
	}
	return w, t
}

func (s *SafariBrowser) Snapshot(ctx context.Context, tabID string) (string, error) {
	return s.Eval(ctx, tabID, snapshotJS)
}

func (s *SafariBrowser) PageText(ctx context.Context, tabID string) (string, error) {
	return s.Eval(ctx, tabID, pageExtractJS)
}

func (s *SafariBrowser) Screenshot(context.Context, string) ([]byte, error) {
	return nil, errors.New("Safari screenshots require macOS Screen Recording permission; use /text or a Chromium/Firefox browser")
}

func (s *SafariBrowser) OpenTab(ctx context.Context, targetURL string) (TabInfo, error) {
	if targetURL == "" {
		targetURL = "about:blank"
	}
	u, _ := json.Marshal(targetURL)
	script := fmt.Sprintf(`tell application "Safari"
		activate
		if (count of windows) = 0 then make new document
		set t to make new tab at end of tabs of front window with properties {URL:%s}
		set current tab of front window to t
		return "1:" & (index of t)
	end tell`, string(u))
	id, err := s.osa(ctx, script)
	if err != nil {
		return TabInfo{}, err
	}
	return TabInfo{ID: id, URL: targetURL}, nil
}

func (s *SafariBrowser) Navigate(ctx context.Context, tabID, targetURL string) error {
	w, t := parseSafariTab(tabID)
	u, _ := json.Marshal(targetURL)
	script := fmt.Sprintf(`tell application "Safari" to set URL of tab %d of window %d to %s`, t, w, string(u))
	_, err := s.osa(ctx, script)
	return err
}

func (s *SafariBrowser) Click(ctx context.Context, tabID, selector string) error {
	selJSON, _ := json.Marshal(selector)
	res, err := s.Eval(ctx, tabID, fmt.Sprintf(clickJS, string(selJSON)))
	if err != nil {
		return err
	}
	if strings.HasPrefix(res, "ERR:") {
		return fmt.Errorf("%s", strings.TrimPrefix(res, "ERR:"))
	}
	return nil
}

func (s *SafariBrowser) Type(ctx context.Context, tabID, selector, text string) error {
	selJSON, _ := json.Marshal(selector)
	txtJSON, _ := json.Marshal(text)
	res, err := s.Eval(ctx, tabID, fmt.Sprintf(typeJS, string(selJSON), string(txtJSON)))
	if err != nil {
		return err
	}
	if strings.HasPrefix(res, "ERR:") {
		return fmt.Errorf("%s", strings.TrimPrefix(res, "ERR:"))
	}
	return nil
}

func (s *SafariBrowser) Press(ctx context.Context, tabID, key string) error {
	keyJSON, _ := json.Marshal(key)
	res, err := s.Eval(ctx, tabID, fmt.Sprintf(pressJS, string(keyJSON)))
	if err != nil {
		return err
	}
	if strings.HasPrefix(res, "ERR:") {
		return fmt.Errorf("%s", strings.TrimPrefix(res, "ERR:"))
	}
	return nil
}

func (s *SafariBrowser) Scroll(ctx context.Context, tabID, direction string, amount int, selector string) error {
	dirJSON, _ := json.Marshal(direction)
	selJSON, _ := json.Marshal(selector)
	res, err := s.Eval(ctx, tabID, fmt.Sprintf(scrollJS, string(dirJSON), amount, string(selJSON)))
	if err != nil {
		return err
	}
	if strings.HasPrefix(res, "ERR:") {
		return fmt.Errorf("%s", strings.TrimPrefix(res, "ERR:"))
	}
	return nil
}

func (s *SafariBrowser) Select(ctx context.Context, tabID, selector, value string) error {
	selJSON, _ := json.Marshal(selector)
	valJSON, _ := json.Marshal(value)
	res, err := s.Eval(ctx, tabID, fmt.Sprintf(selectJS, string(selJSON), string(valJSON)))
	if err != nil {
		return err
	}
	if strings.HasPrefix(res, "ERR:") {
		return fmt.Errorf("%s", strings.TrimPrefix(res, "ERR:"))
	}
	return nil
}

func (s *SafariBrowser) Eval(ctx context.Context, tabID, js string) (string, error) {
	w, t := parseSafariTab(tabID)
	q, _ := json.Marshal(js)
	script := fmt.Sprintf(`tell application "Safari" to do JavaScript %s in tab %d of window %d`, string(q), t, w)
	return s.osa(ctx, script)
}

func (s *SafariBrowser) CloseTab(ctx context.Context, tabID string) error {
	w, t := parseSafariTab(tabID)
	script := fmt.Sprintf(`tell application "Safari" to close tab %d of window %d`, t, w)
	_, err := s.osa(ctx, script)
	return err
}

func (s *SafariBrowser) Close() error { return nil }
