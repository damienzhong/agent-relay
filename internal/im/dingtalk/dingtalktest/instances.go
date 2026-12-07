package dingtalktest

import (
	"encoding/json"
	"net/http"
)

// TopicCardCallback is the card callback topic (卡片回传请求).
const TopicCardCallback = "/v1.0/card/instances/callback"

// Instance is an advanced card's createAndDeliver or update as the server
// got it.
type Instance struct {
	OutTrackID   string
	TemplateID   string            // creates only
	CallbackType string            // creates only
	OpenSpaceID  string            // creates only
	RobotCode    string            // creates only: imRobotOpenDeliverModel.robotCode
	SpaceType    string            // creates only: imRobotOpenDeliverModel.spaceType
	ByKey        bool              // updates only: cardUpdateOptions.updateCardDataByKey
	Params       map[string]string // cardData.cardParamMap
	Body         []byte
}

// RefuseTemplate makes createAndDeliver refuse template t as unknown.
func (s *Server) RefuseTemplate(t string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.badTemplates == nil {
		s.badTemplates = map[string]bool{}
	}
	s.badTemplates[t] = true
}

// Delivers and InstanceUpdates return the advanced card requests.
func (s *Server) Delivers() []Instance {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Instance(nil), s.delivers...)
}

func (s *Server) InstanceUpdates() []Instance {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Instance(nil), s.instUpdates...)
}

type instanceBody struct {
	CardTemplateID string `json:"cardTemplateId"`
	OutTrackID     string `json:"outTrackId"`
	CallbackType   string `json:"callbackType"`
	OpenSpaceID    string `json:"openSpaceId"`
	CardData       struct {
		CardParamMap map[string]string `json:"cardParamMap"`
	} `json:"cardData"`
	ImRobotOpenDeliverModel struct {
		RobotCode string `json:"robotCode"`
		SpaceType string `json:"spaceType"`
	} `json:"imRobotOpenDeliverModel"`
	CardUpdateOptions struct {
		UpdateCardDataByKey bool `json:"updateCardDataByKey"`
	} `json:"cardUpdateOptions"`
}

// deliver is POST /v1.0/card/instances/createAndDeliver.
func (s *Server) deliver(app string, body []byte) (int, any) {
	var in instanceBody
	if json.Unmarshal(body, &in) != nil || in.OutTrackID == "" || in.CardTemplateID == "" || in.OpenSpaceID == "" {
		return http.StatusBadRequest, map[string]string{"code": "param.error", "message": "参数无效"}
	}
	if in.ImRobotOpenDeliverModel.RobotCode != app {
		return http.StatusBadRequest, map[string]string{"code": "invalid.robotCode", "message": "无效的机器人标识"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.badTemplates[in.CardTemplateID] {
		return http.StatusBadRequest, map[string]string{"code": "param.cardTemplateIdInvalid", "message": "模板不存在"}
	}
	s.delivers = append(s.delivers, Instance{OutTrackID: in.OutTrackID, TemplateID: in.CardTemplateID, CallbackType: in.CallbackType,
		OpenSpaceID: in.OpenSpaceID, RobotCode: in.ImRobotOpenDeliverModel.RobotCode, SpaceType: in.ImRobotOpenDeliverModel.SpaceType,
		Params: in.CardData.CardParamMap, Body: body})
	s.knownInst[in.OutTrackID] = true
	return http.StatusOK, map[string]any{"success": true, "result": map[string]string{"outTrackId": in.OutTrackID}}
}

// instanceUpdate is PUT /v1.0/card/instances; an unknown outTrackId is
// refused.
func (s *Server) instanceUpdate(_ string, body []byte) (int, any) {
	var in instanceBody
	if json.Unmarshal(body, &in) != nil || in.OutTrackID == "" {
		return http.StatusBadRequest, map[string]string{"code": "param.error", "message": "参数无效"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.knownInst[in.OutTrackID] {
		return http.StatusBadRequest, map[string]string{"code": "card.notExist", "message": "卡片不存在"}
	}
	s.instUpdates = append(s.instUpdates, Instance{OutTrackID: in.OutTrackID, ByKey: in.CardUpdateOptions.UpdateCardDataByKey,
		Params: in.CardData.CardParamMap, Body: body})
	return http.StatusOK, map[string]any{"success": true}
}

// Tap is a card callback: who tapped which slot of which card.
type Tap struct {
	OutTrackID string
	CorpID     string
	UserID     string
	SpaceType  string // IM_ROBOT for the robot's private chat
	Slot       string // the slot param; "" sends none
}

// JSON is the callback's data as the platform sends it: content is a JSON
// string with cardPrivateData.
func (t Tap) JSON() []byte {
	params := map[string]any{}
	if t.Slot != "" {
		params["slot"] = t.Slot
	}
	content, _ := json.Marshal(map[string]any{"cardPrivateData": map[string]any{"actionIds": []string{}, "params": params}})
	b, _ := json.Marshal(map[string]any{"outTrackId": t.OutTrackID, "corpId": t.CorpID, "userId": t.UserID, "userIdType": 1,
		"spaceType": t.SpaceType, "spaceId": "synthetic-space", "type": "actionCallback", "content": string(content)})
	return b
}

// PushTap delivers a card callback on app's newest connection and returns
// the acknowledgement (its data is the callback's answer).
func (s *Server) PushTap(app string, t Tap) (Ack, error) {
	return s.send(app, typeCallback, TopicCardCallback, string(t.JSON()), true)
}
