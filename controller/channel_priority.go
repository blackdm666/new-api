package controller

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

func GetChannelPriorityOrder(c *gin.Context) {
	order, err := model.GetChannelPriorityOrder()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": order})
}

func ReorderChannelPriority(c *gin.Context) {
	var move model.ChannelPriorityMove
	if err := common.DecodeJson(c.Request.Body, &move); err != nil {
		common.ApiErrorT(c, "Invalid channel priority move")
		return
	}
	order, err := model.ReorderChannelPriority(move)
	if err != nil {
		if errors.Is(err, model.ErrChannelPriorityConflict) || errors.Is(err, model.ErrChannelPriorityInvalid) || errors.Is(err, model.ErrChannelPriorityRange) {
			common.ApiErrorT(c, err.Error())
		} else {
			common.ApiError(c, err)
		}
		return
	}
	if !move.Preview && len(order.Changes) > 0 {
		model.InitChannelCache()
	}
	if move.Preview {
		markAuditLogged(c) // a preview changes nothing
	} else {
		// 88api: the drag handle can renumber several channels at once.
		moved := make([]string, 0, len(order.Changes))
		for _, change := range order.Changes {
			before, after := model.Channel{Priority: change.Previous}, model.Channel{Priority: change.Priority}
			moved = append(moved, fmt.Sprintf("#%d: %d → %d", change.ID, before.GetPriority(), after.GetPriority()))
		}
		recordManageAudit(c, "channel.priority_reorder", map[string]any{"count": len(moved), "channels": moved})
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": order})
}
