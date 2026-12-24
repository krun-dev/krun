package artifact

import (
	"encoding/json"
	"fmt"
	"strings"
)

type packageManagerLock struct {
	name string
	lock string
}

// ValidateWranglerPackageConfig validates package.json and package-manager
// lockfiles before uploading source bundles or scheduling a builder job.
// Missing lockfiles are allowed and fall back to a non-frozen install in the
// builder, matching Cloudflare Workers Builds behavior.
func ValidateWranglerPackageConfig(files map[string]string) error {
	rawPkg, hasPkg := files["package.json"]
	if !hasPkg {
		return nil
	}

	var pkg map[string]any
	if err := json.Unmarshal([]byte(rawPkg), &pkg); err != nil || pkg == nil {
		if err != nil {
			return fmt.Errorf("package.json is not valid JSON: %w", err)
		}
		return fmt.Errorf("package.json is not valid JSON: must be an object")
	}

	var candidates []packageManagerLock
	if _, ok := files["package-lock.json"]; ok {
		candidates = append(candidates, packageManagerLock{name: "npm", lock: "package-lock.json"})
	}
	if _, ok := files["pnpm-lock.yaml"]; ok {
		candidates = append(candidates, packageManagerLock{name: "pnpm", lock: "pnpm-lock.yaml"})
	}
	if _, ok := files["yarn.lock"]; ok {
		candidates = append(candidates, packageManagerLock{name: "yarn", lock: "yarn.lock"})
	}

	_, hasBunText := files["bun.lock"]
	_, hasBunBinary := files["bun.lockb"]
	if hasBunText && hasBunBinary {
		return fmt.Errorf("Only one Bun lockfile is allowed")
	}
	if hasBunText {
		candidates = append(candidates, packageManagerLock{name: "bun", lock: "bun.lock"})
	} else if hasBunBinary {
		candidates = append(candidates, packageManagerLock{name: "bun", lock: "bun.lockb"})
	}

	if len(candidates) > 1 {
		return fmt.Errorf("Exactly one package-manager lockfile is allowed")
	}

	requested := ""
	if rawPM, ok := pkg["packageManager"].(string); ok {
		requested = strings.SplitN(strings.TrimSpace(rawPM), "@", 2)[0]
	}
	if requested != "" && len(candidates) == 1 && requested != candidates[0].name {
		return fmt.Errorf("packageManager does not match %s", candidates[0].lock)
	}
	if requested != "" {
		switch requested {
		case "npm", "pnpm", "yarn", "bun":
		default:
			return fmt.Errorf("Unsupported packageManager: %s", requested)
		}
	}

	if len(candidates) == 1 && candidates[0].name == "npm" {
		var lock struct {
			LockfileVersion int `json:"lockfileVersion"`
		}
		if err := json.Unmarshal([]byte(files["package-lock.json"]), &lock); err != nil {
			return fmt.Errorf("Cloudflare Worker projects require package-lock.json v2 or v3")
		}
		if lock.LockfileVersion != 2 && lock.LockfileVersion != 3 {
			return fmt.Errorf("Cloudflare Worker projects require package-lock.json v2 or v3")
		}
	}

	return nil
}
