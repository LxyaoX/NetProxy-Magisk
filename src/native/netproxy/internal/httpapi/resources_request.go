package httpapi

import (
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/catalog"
)

func resourceDecode(r *http.Request, target any) error {
	if _, err := resourceQuery(r); err != nil {
		return err
	}
	return decodeRequest(r, target)
}

func resourceEmptyRequest(r *http.Request) error {
	if _, err := resourceQuery(r); err != nil {
		return err
	}
	return resourceEmptyBody(r)
}

func resourceEmptyBody(r *http.Request) error {
	if r.Body == nil || r.Body == http.NoBody {
		return nil
	}
	return decodeRequest(r, &struct{}{})
}

func resourceQuery(r *http.Request, allowed ...string) (url.Values, error) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return nil, invalid("查询参数无效")
	}
	for key, values := range query {
		if !slices.Contains(allowed, key) || len(values) != 1 {
			return nil, invalid("包含未知或重复的查询参数")
		}
	}
	return query, nil
}

func resourceGroupQuery(r *http.Request) (string, error) {
	query, err := resourceQuery(r, "group_id")
	if err != nil {
		return "", err
	}
	group := query.Get("group_id")
	return group, resourceGroupID(group, true)
}

func resourceNodeQuery(r *http.Request) (string, string, error) {
	query, err := resourceQuery(r, "group_id", "node_tag")
	if err != nil {
		return "", "", err
	}
	group, tag := query.Get("group_id"), query.Get("node_tag")
	return group, tag, resourceNodeTarget(group, tag)
}

func resourceNodeTarget(group, tag string) error {
	if err := resourceGroupID(group, false); err != nil {
		return err
	}
	if strings.TrimSpace(tag) == "" {
		return invalid("节点标签不能为空")
	}
	return nil
}

func resourceGroupID(group string, optional bool) error {
	if group == "" && optional {
		return nil
	}
	if !catalog.IsValidGroupID(group) {
		return invalid("分组 ID 无效")
	}
	return nil
}
