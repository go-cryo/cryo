package repository

import (
	"context"
	"errors"
	"fmt"

	cryokubernetes "github.com/go-cryo/cryo/internal/kubernetes"
	"github.com/go-cryo/cryo/internal/model"
	wideevent "github.com/govengers/wide-event-logger"
	"gopkg.in/yaml.v3"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

const (
	settingsConfigMapName = "cryo-settings"
	settingsDataKey       = "settings"
)

// SettingsRepositoryOptions configures a SettingsRepository.
type SettingsRepositoryOptions struct {
	ClientSet kubernetes.Interface // required
	Namespace string               // where the settings ConfigMap lives; empty means "default"
}

// SettingsRepository keeps the settings as YAML in the cryo-settings ConfigMap, created with the defaults
// on first read.
type SettingsRepository struct {
	clientSet kubernetes.Interface
	namespace string
}

// NewSettingsRepository builds the repository from options.
func NewSettingsRepository(options *SettingsRepositoryOptions) (*SettingsRepository, error) {
	if options == nil || options.ClientSet == nil {
		return nil, errors.New("settings repository: ClientSet is required")
	}
	return &SettingsRepository{clientSet: options.ClientSet, namespace: targetNamespace(options.Namespace, "")}, nil
}

// Get returns the settings.
func (r *SettingsRepository) Get(ctx context.Context) (*model.Settings, error) {
	configMap, err := r.configMap(ctx)
	if err != nil {
		return nil, err
	}
	return parseSettings(configMap)
}

// Update changes the non-nil values of input, guarded by the read resourceVersion (DAT-008).
func (r *SettingsRepository) Update(ctx context.Context, input *model.UpdateSettingsInput) (*model.Settings, error) {
	configMap, err := r.configMap(ctx)
	if err != nil {
		return nil, err
	}
	settings, err := parseSettings(configMap)
	if err != nil {
		return nil, err
	}
	if input.DefaultStorageClassName != nil {
		settings.DefaultStorageClassName = *input.DefaultStorageClassName
	}
	if input.DefaultRetention != nil {
		settings.DefaultRetention = input.DefaultRetention
	}
	if input.ClearDefaultRetention {
		settings.DefaultRetention = nil
	}
	if input.JobTTLSeconds != nil {
		settings.JobTTLSeconds = *input.JobTTLSeconds
	}
	if input.JobDeadlineSeconds != nil {
		settings.JobDeadlineSeconds = *input.JobDeadlineSeconds
	}
	data, err := yaml.Marshal(settings)
	if err != nil {
		return nil, fmt.Errorf("marshalling settings: %w", err)
	}
	if configMap.Data == nil {
		configMap.Data = map[string]string{}
	}
	configMap.Data[settingsDataKey] = string(data)
	if _, err := r.clientSet.CoreV1().ConfigMaps(r.namespace).Update(ctx, configMap, metav1.UpdateOptions{}); err != nil {
		return nil, fmt.Errorf("updating settings configmap: %w", mapError(err))
	}
	return settings, nil
}

// configMap reads the settings ConfigMap, creating it with the defaults when it does not exist yet.
func (r *SettingsRepository) configMap(ctx context.Context) (*corev1.ConfigMap, error) {
	configMap, err := r.clientSet.CoreV1().ConfigMaps(r.namespace).Get(ctx, settingsConfigMapName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return r.createDefault(ctx)
	}
	if err != nil {
		return nil, fmt.Errorf("getting settings configmap: %w", mapError(err))
	}
	return configMap, nil
}

func (r *SettingsRepository) createDefault(ctx context.Context) (*corev1.ConfigMap, error) {
	data, err := yaml.Marshal(model.DefaultSettings())
	if err != nil {
		return nil, fmt.Errorf("marshalling default settings: %w", err)
	}
	configMap := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      settingsConfigMapName,
			Namespace: r.namespace,
			Labels:    map[string]string{cryokubernetes.LabelSettings: "true"},
		},
		Data: map[string]string{settingsDataKey: string(data)},
	}
	created, err := r.clientSet.CoreV1().ConfigMaps(r.namespace).Create(ctx, configMap, metav1.CreateOptions{})
	if err != nil {
		return nil, fmt.Errorf("creating default settings configmap: %w", mapError(err))
	}
	wideevent.FromContext(ctx).Bool("settings.defaults_created", true)
	return created, nil
}

// parseSettings reads the settings YAML; a missing key means the defaults, a zero job TTL or deadline
// the default one.
func parseSettings(configMap *corev1.ConfigMap) (*model.Settings, error) {
	raw, found := configMap.Data[settingsDataKey]
	if !found {
		return model.DefaultSettings(), nil
	}
	var settings model.Settings
	if err := yaml.Unmarshal([]byte(raw), &settings); err != nil {
		return nil, fmt.Errorf("parsing settings yaml: %w: %w", model.ErrInvalid, err)
	}
	if settings.JobTTLSeconds == 0 {
		settings.JobTTLSeconds = model.DefaultJobTTLSeconds
	}
	if settings.JobDeadlineSeconds == 0 {
		settings.JobDeadlineSeconds = model.DefaultJobDeadlineSeconds
	}
	return &settings, nil
}
