package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
)

const smartCartKeyPath = "/share/smartcart_internal.key"

func smartCartBaseURL() string {
	if v := strings.TrimSpace(os.Getenv("SMARTCART_URL")); v != "" {
		return strings.TrimRight(v, "/")
	}
	return "http://127.0.0.1:8096"
}

func getSmartCartKey() string {
	raw, err := os.ReadFile(smartCartKeyPath)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

func callSmartCartAPI(method, path string, payload interface{}) (map[string]interface{}, error) {
	key := getSmartCartKey()
	if key == "" {
		return nil, fmt.Errorf("SmartCart ainda não gerou a chave em %s (verifique se o add-on SmartCart está rodando)", smartCartKeyPath)
	}
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, smartCartBaseURL()+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-API-Key", key)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	var parsed map[string]interface{}
	_ = json.Unmarshal(respBytes, &parsed)
	if resp.StatusCode >= 400 {
		errMsg := fmt.Sprintf("HTTP %d", resp.StatusCode)
		if parsed != nil {
			if e, ok := parsed["error"].(string); ok && e != "" {
				errMsg = e
			}
		}
		return nil, fmt.Errorf("%s", errMsg)
	}
	if parsed == nil {
		parsed = map[string]interface{}{}
	}
	return parsed, nil
}

func buildSmartCartContext(entities []HAEntityState) string {
	for _, e := range entities {
		if e.EntityID != "sensor.lista_compras_status" || e.State == "unavailable" || e.State == "unknown" {
			continue
		}
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("- Lista de Compras (SmartCart): %s item(ns) pendente(s)", e.State))
		if itens, ok := e.Attributes["itens_pendentes"].([]interface{}); ok && len(itens) > 0 {
			var names []string
			for i, it := range itens {
				if i >= 10 {
					names = append(names, fmt.Sprintf("+%d", len(itens)-10))
					break
				}
				names = append(names, fmt.Sprintf("%v", it))
			}
			sb.WriteString(fmt.Sprintf(" (%s)", strings.Join(names, ", ")))
		}
		if repor, ok := e.Attributes["itens_para_repor"].([]interface{}); ok && len(repor) > 0 {
			var due []string
			for i, r := range repor {
				if i >= 6 {
					break
				}
				due = append(due, fmt.Sprintf("%v", r))
			}
			sb.WriteString(fmt.Sprintf("; para repor em breve: %s", strings.Join(due, ", ")))
		}
		if mSpend, ok := e.Attributes["gasto_mes_brl"].(float64); ok && mSpend > 0 {
			sb.WriteString(fmt.Sprintf("; gasto no mês: R$ %.2f", mSpend))
		}
		if mStore, ok := e.Attributes["melhor_mercado"].(string); ok && mStore != "" {
			sb.WriteString(fmt.Sprintf("; melhor mercado: %s", mStore))
		}
		if mDay, ok := e.Attributes["melhor_dia_semana"].(string); ok && mDay != "" {
			sb.WriteString(fmt.Sprintf(" (%s)", mDay))
		}
		sb.WriteString("\n")
		return sb.String()
	}
	return ""
}

func executeSmartCartTool(args map[string]interface{}) (map[string]interface{}, bool, string) {
	acao, _ := args["acao"].(string)
	acao = strings.ToLower(strings.TrimSpace(acao))

	switch acao {
	case "adicionar":
		var itemNames []string
		if arr, ok := args["itens"].([]interface{}); ok {
			for _, v := range arr {
				if s := strings.TrimSpace(fmt.Sprintf("%v", v)); s != "" {
					itemNames = append(itemNames, s)
				}
			}
		} else if s, ok := args["itens"].(string); ok && strings.TrimSpace(s) != "" {
			for _, part := range strings.Split(s, ",") {
				if p := strings.TrimSpace(part); p != "" {
					itemNames = append(itemNames, p)
				}
			}
		}
		if single, _ := args["item"].(string); strings.TrimSpace(single) != "" && len(itemNames) == 0 {
			itemNames = append(itemNames, strings.TrimSpace(single))
		}
		if len(itemNames) == 0 {
			return map[string]interface{}{"ok": false, "error": "informe 'item' ou 'itens' para adicionar"}, false, ""
		}

		qty := 1.0
		if q, ok := args["quantidade"].(float64); ok && q > 0 {
			qty = q
		}
		unit, _ := args["unidade"].(string)

		var added []string
		var errs []string
		for _, name := range itemNames {
			_, err := callSmartCartAPI(http.MethodPost, "/api/v1/list/items", map[string]interface{}{
				"name":        name,
				"planned_qty": qty,
				"unit":        strings.TrimSpace(unit),
			})
			if err != nil {
				errs = append(errs, fmt.Sprintf("%s: %v", name, err))
			} else {
				added = append(added, name)
			}
		}
		if len(added) == 0 {
			return map[string]interface{}{"ok": false, "error": strings.Join(errs, "; ")}, false, ""
		}
		return map[string]interface{}{"ok": true, "acao": "adicionar", "adicionados": added, "erros": errs}, false, "Lista: +" + strings.Join(added, ", ")

	case "listar", "sugestoes":
		dash, err := callSmartCartAPI(http.MethodGet, "/api/v1/dashboard", nil)
		if err != nil {
			return map[string]interface{}{"ok": false, "error": err.Error()}, false, ""
		}
		return map[string]interface{}{
			"ok":                    true,
			"active_list":           dash["active_list"],
			"cart_summary":          dash["cart_summary"],
			"replenish_suggestions": dash["replenish_suggestions"],
			"quick_stats":           dash["quick_stats"],
		}, false, "Lista consultada"

	case "historico_item":
		needle, _ := args["item"].(string)
		needle = strings.ToLower(strings.TrimSpace(needle))
		if needle == "" {
			return map[string]interface{}{"ok": false, "error": "informe o nome do item"}, false, ""
		}
		catResp, err := callSmartCartAPI(http.MethodGet, "/api/v1/catalog", nil)
		if err != nil {
			return map[string]interface{}{"ok": false, "error": err.Error()}, false, ""
		}
		items, _ := catResp["items"].([]interface{})
		var matchedID string
		for _, rawIt := range items {
			m, ok := rawIt.(map[string]interface{})
			if !ok {
				continue
			}
			nm := strings.ToLower(fmt.Sprintf("%v", m["name"]))
			if nm == needle || strings.Contains(nm, needle) {
				matchedID = fmt.Sprintf("%v", m["id"])
				if nm == needle {
					break
				}
			}
		}
		if matchedID == "" {
			return map[string]interface{}{"ok": false, "error": fmt.Sprintf("item '%s' ainda não está no catálogo", needle)}, false, ""
		}
		histResp, err := callSmartCartAPI(http.MethodGet, "/api/v1/items/"+matchedID+"/history", nil)
		if err != nil {
			return map[string]interface{}{"ok": false, "error": err.Error()}, false, ""
		}
		return map[string]interface{}{"ok": true, "item": histResp["item"], "history": histResp["history"]}, false, "Histórico de preço"

	default:
		return map[string]interface{}{"ok": false, "error": "acao inválida para lista_compras"}, false, ""
	}
}
