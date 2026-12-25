package companion

import (
	"context"
	"net/http"
)

func (c *Client) Publish(ctx context.Context, data []byte) error {
	if len(data) == 0 || len(data) > maxPayload {
		return errPayload
	}
	_, err := c.request(ctx, http.MethodPost, "alerts", data)
	return err
}
