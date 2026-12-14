package serviceapi

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

const maxFrameSize = 32 << 20

func (c *Client) doRequest(ctx context.Context, method string, payload []byte, firstDataFrameOnly bool) ([]byte, error) {
	var firstData []byte
	err := c.readResponse(ctx, method, payload, func(content []byte) (bool, error) {
		if firstData == nil {
			firstData = content
		}
		return firstDataFrameOnly, nil
	})
	if err != nil {
		return nil, err
	}
	return firstData, nil
}

func (c *Client) subscribe(ctx context.Context, method string, request any, consume func([]byte) error) error {
	payload, err := (wireCodec{}).Marshal(request)
	if err != nil {
		return err
	}
	return c.readResponse(ctx, method, payload, func(content []byte) (bool, error) {
		return false, consume(content)
	})
}

func (c *Client) readResponse(ctx context.Context, method string, payload []byte, consume func([]byte) (bool, error)) error {
	if len(payload) > maxFrameSize {
		return fmt.Errorf("Service API request frame is too large: %d", len(payload))
	}
	var requestBody bytes.Buffer
	requestBody.WriteByte(0)
	if err := binary.Write(&requestBody, binary.BigEndian, uint32(len(payload))); err != nil {
		return err
	}
	requestBody.Write(payload)

	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+method, &requestBody)
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/grpc-web+proto")
	request.Header.Set("Accept", "application/grpc-web+proto")
	request.Header.Set("X-Grpc-Web", "1")
	request.Header.Set("X-User-Agent", "netproxyctl/1")
	if c.secret != "" {
		request.Header.Set("Authorization", "Bearer "+c.secret)
	}
	response, err := c.httpClient.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	stopClose := context.AfterFunc(ctx, func() { _ = response.Body.Close() })
	defer stopClose()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
		err := &HTTPError{Status: response.StatusCode, body: strings.TrimSpace(string(body))}
		switch response.StatusCode {
		case http.StatusRequestTimeout, http.StatusTooManyRequests, http.StatusInternalServerError,
			http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			return &retryableError{err}
		}
		return err
	}

	receivedData := false
	for {
		if err = ctx.Err(); err != nil {
			return err
		}
		// 保持逐帧无预读读取，避免在 consumer 返回前提前消费后续流帧破坏背压。
		content, trailer, readErr := readFrame(response.Body)
		if err = ctx.Err(); err != nil {
			return err
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				// reF1nd 的无 trailer 兼容只接受帧边界 EOF，不能接受截断的后续帧。
				if receivedData {
					return nil
				}
				return errors.New("Service API response ended without gRPC status")
			}
			return readErr
		}
		if trailer {
			return nil
		}
		receivedData = true
		stop, err := consume(content)
		if err != nil || stop {
			return err
		}
	}
}

func readFrame(reader io.Reader) ([]byte, bool, error) {
	var header [5]byte
	if n, err := io.ReadFull(reader, header[:]); err != nil {
		if n > 0 && errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		return nil, false, err
	}
	length := binary.BigEndian.Uint32(header[1:])
	if length > maxFrameSize {
		return nil, false, fmt.Errorf("Service API frame is too large: %d", length)
	}
	content := make([]byte, length)
	if _, err := io.ReadFull(reader, content); err != nil {
		// 已读到帧头时，即使正文一个字节都没有，也不是正常的帧边界 EOF。
		if errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		return nil, false, err
	}
	if header[0]&0x80 != 0 {
		return nil, true, parseTrailer(content)
	}
	if header[0] != 0 {
		return nil, false, fmt.Errorf("unsupported Service API frame flag: 0x%02x", header[0])
	}
	return content, false, nil
}

func parseTrailer(content []byte) error {
	statusCode := -1
	statusMessage := ""
	for line := range strings.SplitSeq(strings.ReplaceAll(string(content), "\r\n", "\n"), "\n") {
		key, value, found := strings.Cut(line, ":")
		if !found {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "grpc-status":
			var err error
			statusCode, err = strconv.Atoi(strings.TrimSpace(value))
			if err != nil {
				return fmt.Errorf("invalid Service API grpc-status: %q", value)
			}
		case "grpc-message":
			rawMessage := strings.TrimSpace(value)
			if decoded, err := url.PathUnescape(rawMessage); err == nil {
				statusMessage = decoded
			} else {
				statusMessage = rawMessage
			}
		}
	}
	if statusCode < 0 {
		return errors.New("Service API response has no grpc-status")
	}
	if statusCode != 0 {
		if statusMessage == "" {
			statusMessage = "unknown error"
		}
		err := fmt.Errorf("gRPC status %d: %s", statusCode, statusMessage)
		switch statusCode {
		case 4, 8, 10, 14: // DeadlineExceeded、ResourceExhausted、Aborted、Unavailable。
			return &retryableError{err}
		}
		return err
	}
	return nil
}
