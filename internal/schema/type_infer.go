package schema

import (
	"fmt"
	"math"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var uuidRegex = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func inferFieldType(key string, values []string, distinctCount int) string {
	nonEmpty := make([]string, 0, len(values))
	for _, v := range values {
		t := strings.TrimSpace(v)
		if t != "" {
			nonEmpty = append(nonEmpty, t)
		}
	}
	if len(nonEmpty) == 0 {
		return "string"
	}
	allMatch := func(fn func(string) bool) bool {
		for _, v := range nonEmpty {
			if !fn(v) {
				return false
			}
		}
		return true
	}
	lk := strings.ToLower(key)
	if allMatch(func(v string) bool {
		if net.ParseIP(v) != nil {
			return true
		}
		if host, _, err := net.SplitHostPort(v); err == nil && net.ParseIP(host) != nil {
			return true
		}
		return false
	}) {
		return "ip_address"
	}
	if allMatch(uuidRegex.MatchString) {
		return "uuid"
	}
	if (strings.Contains(lk, "status") || strings.Contains(lk, "http")) && allMatch(func(v string) bool {
		n, err := strconv.Atoi(v)
		return err == nil && n >= 100 && n <= 599
	}) {
		return "http_status"
	}
	if allMatch(func(v string) bool {
		hasUnit := strings.HasSuffix(v, "ns") || strings.HasSuffix(v, "us") || strings.HasSuffix(v, "µs") || strings.HasSuffix(v, "ms") || strings.HasSuffix(v, "s") || strings.HasSuffix(v, "m") || strings.HasSuffix(v, "h")
		if !hasUnit {
			return false
		}
		_, err := time.ParseDuration(v)
		return err == nil
	}) {
		return "duration"
	}
	if allMatch(func(v string) bool {
		lv := strings.ToLower(v)
		return strings.HasPrefix(lv, "http://") || strings.HasPrefix(lv, "https://") || strings.HasPrefix(lv, "ws://") || strings.HasPrefix(lv, "wss://")
	}) {
		return "url"
	}
	if allMatch(func(v string) bool {
		return strings.HasPrefix(v, "/") && !strings.HasPrefix(v, "//") && !strings.ContainsAny(v, " \t")
	}) {
		return "path"
	}
	if allMatch(func(v string) bool {
		_, err := time.Parse(time.RFC3339Nano, v)
		return err == nil
	}) {
		return "timestamp"
	}
	if allMatch(func(v string) bool {
		lv := strings.ToLower(v)
		return lv == "true" || lv == "false"
	}) {
		return "boolean"
	}
	if allMatch(func(v string) bool {
		_, err := strconv.ParseInt(v, 10, 64)
		return err == nil
	}) {
		return "integer"
	}
	if allMatch(func(v string) bool {
		f, err := strconv.ParseFloat(v, 64)
		return err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
	}) {
		return "float"
	}
	if len(nonEmpty) >= 3 && distinctCount <= 10 && distinctCount < len(nonEmpty) {
		return "enum"
	}
	return "string"
}

func heuristicGuess(key, inferredType string) (string, string, string, string) {
	lk := strings.ToLower(key)
	switch {
	case strings.Contains(lk, "trace_id") || strings.Contains(lk, "req_id") || strings.Contains(lk, "request_id") || strings.Contains(lk, "correlation_id") || strings.Contains(lk, "span_id"):
		return "Distributed request or trace correlation identifier", "correlation_id", "high", "Matched correlation/trace identifier key name"
	case strings.Contains(lk, "dur_ms") || strings.Contains(lk, "latency") || strings.Contains(lk, "duration") || strings.Contains(lk, "elapsed") || inferredType == "duration":
		return "Request or operation execution duration", "latency_duration", "high", "Matched duration/latency key or duration literal"
	case lk == "uid" || strings.Contains(lk, "user_id") || lk == "user" || strings.Contains(lk, "username") || strings.Contains(lk, "account_id"):
		return "Authenticated user or account identifier", "user_identifier", "high", "Matched user identifier key name"
	case inferredType == "ip_address" || strings.Contains(lk, "remote_addr") || strings.Contains(lk, "upstream_addr") || strings.Contains(lk, "client_ip") || lk == "ip":
		return "Client or upstream network IP/endpoint address", "network_endpoint", "high", "Matched network address key or IP pattern"
	case inferredType == "http_status" || strings.Contains(lk, "status_code") || strings.Contains(lk, "http.status") || (lk == "status" && inferredType == "integer"):
		return "HTTP response status code", "http_status", "high", "Matched status key and HTTP status code range"
	case lk == "status":
		return "Operation or record status indicator", "status_indicator", "medium", "Matched status key with non-numeric values"
	case lk == "method" || strings.Contains(lk, "http.request.method") || strings.Contains(lk, "http_method"):
		return "HTTP request verb/method", "http_method", "high", "Matched HTTP method key name"
	case inferredType == "url" || inferredType == "path" || lk == "path" || lk == "uri" || lk == "url" || lk == "endpoint":
		return "HTTP request URL, URI, or filesystem path", "request_path", "medium", "Matched path/URL key or value prefix"
	case lk == "error" || lk == "err" || lk == "reason" || strings.Contains(lk, "error_code") || strings.Contains(lk, "err_msg"):
		return "Error reason, code, or failure diagnostic detail", "error_detail", "high", "Matched error detail key name"
	case lk == "env" || lk == "environment" || lk == "region" || lk == "zone" || lk == "cluster":
		return "Runtime environment or deployment topology tag", "deployment_context", "medium", "Matched deployment environment key name"
	default:
		return fmt.Sprintf("Custom log attribute (%s)", inferredType), inferredType, "low", "Inferred from dynamic field values"
	}
}
