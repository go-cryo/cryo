package server

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/go-cryo/cryo/internal/model"
	"github.com/rs/zerolog/log"
)

func (s *Server) registerBackupJobRoutes(router gin.IRouter) {
	router.GET("/backupjobs", s.listBackupJobsHandler())
	router.GET("/backupjobs/:namespace/:name", s.getBackupJobHandler())
	router.POST("/backupjobs", s.createBackupJobHandler())
	router.PUT("/backupjobs/:namespace/:name", s.updateBackupJobHandler())
	router.DELETE("/backupjobs/:namespace/:name", s.deleteBackupJobHandler())
	router.POST("/backupjobs/:namespace/:name/trigger", s.triggerBackupJobHandler())
	router.GET("/backupjobs/:namespace/:name/runs", s.listBackupRunsHandler())
}

func (s *Server) listBackupJobsHandler() gin.HandlerFunc {
	return func(c *gin.Context) {
		jobs, err := s.BackupJobProvider.List(c.Request.Context())
		if err != nil {
			log.Error().Err(err).Msg("failed to list backup jobs")
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to list backup jobs"})
			return
		}

		c.JSON(http.StatusOK, jobs)
	}
}

func (s *Server) getBackupJobHandler() gin.HandlerFunc {
	return func(c *gin.Context) {
		namespace := c.Param("namespace")
		name := c.Param("name")

		job, err := s.BackupJobProvider.Get(c.Request.Context(), namespace, name)
		if err != nil {
			log.Error().Err(err).Str("namespace", namespace).Str("name", name).Msg("failed to get backup job")
			c.JSON(http.StatusNotFound, gin.H{"error": "backup job not found"})
			return
		}

		c.JSON(http.StatusOK, job)
	}
}

func (s *Server) createBackupJobHandler() gin.HandlerFunc {
	return func(c *gin.Context) {
		var req model.CreateBackupJobInput
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
			return
		}

		if req.Name == "" || req.Type == "" || req.Schedule == "" || req.RepositoryRef == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "name, type, schedule, and repositoryRef are required"})
			return
		}

		job, err := s.BackupJobProvider.Create(c.Request.Context(), &req)
		if invalidField(c, err) {
			return
		}
		if err != nil {
			log.Error().Err(err).Str("name", req.Name).Msg("failed to create backup job")
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to create backup job"})
			return
		}

		c.JSON(http.StatusCreated, job)
	}
}

func (s *Server) updateBackupJobHandler() gin.HandlerFunc {
	return func(c *gin.Context) {
		namespace := c.Param("namespace")
		name := c.Param("name")

		var req model.UpdateBackupJobInput
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
			return
		}

		job, err := s.BackupJobProvider.Update(c.Request.Context(), namespace, name, &req)
		if invalidField(c, err) {
			return
		}
		if err != nil {
			log.Error().Err(err).Str("namespace", namespace).Str("name", name).Msg("failed to update backup job")
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to update backup job"})
			return
		}

		c.JSON(http.StatusOK, job)
	}
}

func (s *Server) deleteBackupJobHandler() gin.HandlerFunc {
	return func(c *gin.Context) {
		namespace := c.Param("namespace")
		name := c.Param("name")

		if err := s.BackupJobProvider.Delete(c.Request.Context(), namespace, name); err != nil {
			log.Error().Err(err).Str("namespace", namespace).Str("name", name).Msg("failed to delete backup job")
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to delete backup job"})
			return
		}

		c.Status(http.StatusNoContent)
	}
}

func (s *Server) triggerBackupJobHandler() gin.HandlerFunc {
	return func(c *gin.Context) {
		namespace := c.Param("namespace")
		name := c.Param("name")

		run, err := s.BackupJobProvider.Trigger(c.Request.Context(), namespace, name)
		if errors.Is(err, model.ErrNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "backup job not found"})
			return
		}
		if err != nil {
			log.Error().Err(err).Str("namespace", namespace).Str("name", name).Msg("failed to trigger backup job")
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to trigger backup job"})
			return
		}

		// The started run, so the caller can follow it in the runs list by its name.
		c.JSON(http.StatusAccepted, run)
	}
}

func (s *Server) listBackupRunsHandler() gin.HandlerFunc {
	return func(c *gin.Context) {
		namespace := c.Param("namespace")
		name := c.Param("name")

		runs, err := s.BackupJobProvider.Runs(c.Request.Context(), namespace, name)
		if err != nil {
			log.Error().Err(err).Str("namespace", namespace).Str("name", name).Msg("failed to list backup runs")
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to list backup runs"})
			return
		}

		c.JSON(http.StatusOK, runs)
	}
}

// invalidField answers 400 naming the field when err is a *model.FieldError, and reports whether it did.
func invalidField(ginContext *gin.Context, err error) bool {
	var fieldError *model.FieldError
	if !errors.As(err, &fieldError) {
		return false
	}
	ginContext.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "field": fieldError.Field})
	return true
}
