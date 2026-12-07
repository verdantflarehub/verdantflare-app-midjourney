package mjclient

import (
	"context"
	"fmt"
	"github.com/ehmo/mj/internal/mjapi"
)

// DownloadCells keeps authenticated media reads on this account's browser.
// The channel owns durability and filenames, so no upstream paths are accepted.
func (c *Client) DownloadCells(ctx context.Context, j mjapi.Job) ([][]byte, error) {
	var result [][]byte
	for _, asset := range mjapi.Assets(j) {
		if asset.Kind != mjapi.AssetCell {
			continue
		}
		b, _, err := c.browserGet(ctx, asset.URL)
		if err != nil {
			return nil, err
		}
		if len(b) == 0 || len(b) > 20<<20 {
			return nil, fmt.Errorf("invalid image size")
		}
		result = append(result, b)
	}
	if len(result) != 1 && len(result) != 4 {
		return nil, fmt.Errorf("incomplete output set")
	}
	return result, nil
}
