package httpapi

import "github.com/yentencoin/Yenten-Explorer-Go/internal/captcha"

func issueTargetKind(issue *captcha.Issue) string { return issue.TargetKind }
