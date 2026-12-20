package model

import "context"

// ConfiguredGroupModels includes temporarily disabled channels. Health must not
// change the first group matching a model when cross-group retry is off.
func ConfiguredGroupModels(ctx context.Context, groups []string) (map[string][]string, error) {
	result := make(map[string][]string, len(groups))
	if len(groups) == 0 {
		return result, nil
	}
	var records []Ability
	err := DB.WithContext(ctx).Model(&Ability{}).Distinct("group", "model").
		Where(map[string]any{"group": groups}).Order("model").Find(&records).Error
	if err != nil {
		return nil, err
	}
	allowed := make(map[string]bool, len(groups))
	for _, group := range groups {
		allowed[group] = true
	}
	for _, r := range records {
		// The SQL collation can be case-insensitive. Only return exact matches.
		if allowed[r.Group] {
			result[r.Group] = append(result[r.Group], r.Model)
		}
	}
	return result, nil
}
