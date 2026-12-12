package zkill

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
)

// APIKill is one entry from the zKill query API.
type APIKill struct {
	KillmailID int64           `json:"killmail_id"`
	ZKB        json.RawMessage `json:"zkb"`
}

// CharacterMonth lists a character's killmails for one month page. The query
// API is paced separately from R2Z2 (Options.APIInterval).
func (c *Client) CharacterMonth(ctx context.Context, characterID int64, year, month, page int) ([]APIKill, error) {
	url := fmt.Sprintf("%s/api/kills/characterID/%d/year/%d/month/%d/page/%d/", c.o.BaseAPI, characterID, year, month, page)
	resp, err := c.get(ctx, &c.api, url, whole)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, err
	}
	var errObj struct {
		Error any `json:"error"`
	}
	if json.Unmarshal(body, &errObj) == nil && errObj.Error != nil {
		return nil, fmt.Errorf("zkill: query API error: %v", errObj.Error)
	}
	var kills []APIKill
	if err := json.Unmarshal(body, &kills); err != nil {
		return nil, fmt.Errorf("zkill: decode character month: %w", err)
	}
	return kills, nil
}
