package networklatencyexporter

import (
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"strconv"
	"strings"

	mon "github.com/Netcracker/qubership-monitoring-operator/api/v1"
	"github.com/Netcracker/qubership-monitoring-operator/controllers/utils"
	prom "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1"
	apps "k8s.io/api/apps/v1"
	core "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/utils/ptr"
)

const (
	ownerLabel = "monitoring.netcracker.com/network-latency-owner"
	nameLabel  = "app.kubernetes.io/name"
)

func metadata(cr *mon.PlatformMonitoring, name string) metav1.ObjectMeta {
	label := utils.TruncLabel(name)
	return metav1.ObjectMeta{Name: name, Namespace: cr.Namespace, Labels: map[string]string{
		"name": label, nameLabel: label, "app.kubernetes.io/component": "networkLatencyExporter",
		"app.kubernetes.io/part-of": "monitoring", "app.kubernetes.io/managed-by": "monitoring-operator",
		ownerLabel: string(cr.UID),
	}}
}

func service(cr *mon.PlatformMonitoring) *core.Service {
	name := cr.Spec.NetworkLatencyExporter.Name
	s := &core.Service{ObjectMeta: metadata(cr, name)}
	s.Spec.Selector = map[string]string{nameLabel: name}
	s.Spec.Type = core.ServiceTypeClusterIP
	for _, p := range ports() {
		s.Spec.Ports = append(s.Spec.Ports, core.ServicePort{Name: p.Name, Protocol: p.Protocol, Port: p.ContainerPort, TargetPort: intstr.FromInt32(p.ContainerPort)})
	}
	return s
}

func ports() []core.ContainerPort {
	return []core.ContainerPort{
		{Name: "telegraf-statsd", ContainerPort: 8125, Protocol: core.ProtocolTCP},
		{Name: "telegraf-tcp", ContainerPort: 8094, Protocol: core.ProtocolTCP},
		{Name: "telegraf-udp", ContainerPort: 8092, Protocol: core.ProtocolUDP},
		{Name: "metrics", ContainerPort: 9273, Protocol: core.ProtocolTCP},
	}
}

func monitor(cr *mon.PlatformMonitoring) *prom.ServiceMonitor {
	cfg := cr.Spec.NetworkLatencyExporter
	m := &prom.ServiceMonitor{ObjectMeta: metadata(cr, cfg.Name)}
	m.Labels["app.kubernetes.io/component"] = "monitoring"
	m.Labels["app.kubernetes.io/processed-by-operator"] = "victoriametrics-operator"
	m.Spec.JobLabel = cfg.Name
	m.Spec.Selector.MatchLabels = map[string]string{nameLabel: cfg.Name}
	m.Spec.Endpoints = []prom.Endpoint{{Port: "metrics", Path: "/metrics", Scheme: ptr.To(prom.Scheme("http")),
		Interval: prom.Duration(cmp.Or(cfg.ServiceMonitor.Interval, "30s")), ScrapeTimeout: prom.Duration(cmp.Or(cfg.ServiceMonitor.ScrapeTimeout, "20s"))}}
	return m
}

func daemonSet(cr *mon.PlatformMonitoring, sa string, openShift bool) (*apps.DaemonSet, error) {
	return buildDaemonSet(cr, sa, openShift, "/etc/latency-approval/spec.json")
}

func buildDaemonSet(cr *mon.PlatformMonitoring, sa string, openShift bool, approvalFile string) (*apps.DaemonSet, error) {
	c := cr.Spec.NetworkLatencyExporter
	if strings.TrimSpace(c.Image) == "" {
		return nil, fmt.Errorf("networkLatencyExporter.image is required when installed")
	}
	if err := utils.ValidatePodSecurityContext(c.SecurityContext); err != nil {
		return nil, err
	}
	security := c.SecurityContext.DeepCopy()
	if security == nil {
		security = utils.HardenedPodSecurityContext(openShift)
		if !openShift {
			security.RunAsUser = ptr.To(int64(2001))
			security.RunAsGroup = ptr.To(int64(2001))
			security.FSGroup = ptr.To(int64(2001))
		}
	}
	security.RunAsNonRoot = ptr.To(true)
	security.SeccompProfile = &core.SeccompProfile{Type: core.SeccompProfileTypeRuntimeDefault}
	containerSecurity := utils.HardenedContainerSecurityContext()
	// Full privilege requires the exact configuration approved by the chart administrator.
	// A different CR, image, account or arguments cannot inherit this grant.
	if approved := os.Getenv("NETWORK_LATENCY_EXPORTER_PRIVILEGED_SHA256"); approved != "" && cr.Namespace == os.Getenv("WATCH_NAMESPACE") && cr.Name == "platformmonitoring" {
		data, err := os.ReadFile(approvalFile)
		if err != nil {
			return nil, fmt.Errorf("read exporter approval: %w", err)
		}
		if fmt.Sprintf("%x", sha256.Sum256(data)) != approved {
			return nil, fmt.Errorf("exporter approval checksum mismatch")
		}
		var expected mon.NetworkLatencyExporter
		if err := json.Unmarshal(data, &expected); err != nil {
			return nil, fmt.Errorf("invalid exporter privilege configuration: %w", err)
		}
		expected.Paused = c.Paused
		if !equality.Semantic.DeepEqual(&expected, c) {
			return nil, fmt.Errorf("privileged exporter configuration differs from the Helm release")
		}
		containerSecurity = &core.SecurityContext{Privileged: ptr.To(true), AllowPrivilegeEscalation: ptr.To(true), ReadOnlyRootFilesystem: ptr.To(true)}
	} else if allowed := os.Getenv("NETWORK_LATENCY_EXPORTER_NET_RAW"); allowed != "" && allowed == cr.Namespace+"/"+cr.Name+"/"+c.Name+"@"+c.Image {
		containerSecurity.Capabilities.Add = []core.Capability{"NET_RAW"}
	}
	ds := &apps.DaemonSet{ObjectMeta: metadata(cr, c.Name)}
	ds.Annotations = maps.Clone(c.Annotations)
	ds.Spec.Selector = &metav1.LabelSelector{MatchLabels: map[string]string{nameLabel: c.Name}}
	ds.Spec.UpdateStrategy = apps.DaemonSetUpdateStrategy{Type: apps.RollingUpdateDaemonSetStrategyType,
		RollingUpdate: &apps.RollingUpdateDaemonSet{MaxUnavailable: ptr.To(intstr.FromInt(1)), MaxSurge: ptr.To(intstr.FromInt(0))}}
	pod := &ds.Spec.Template
	pod.Labels = metadata(cr, c.Name).Labels
	delete(pod.Labels, ownerLabel)
	version := "latest"
	if i := strings.LastIndex(c.Image, ":"); i > strings.LastIndex(c.Image, "/") {
		version = c.Image[i+1:]
	}
	for k, v := range map[string]string{
		"app.kubernetes.io/instance":   utils.TruncLabel(strings.TrimSuffix(cr.Namespace[:min(len(cr.Namespace), 26)], "-") + "-" + c.Name),
		"app.kubernetes.io/technology": "go",
		"app.kubernetes.io/version":    utils.TruncLabel(version),
	} {
		pod.Labels[k] = v
		ds.Labels[k] = v
	}
	maps.Copy(ds.Labels, c.AdditionalLabels)
	maps.Copy(ds.Labels, c.Labels)
	maps.Copy(pod.Labels, c.Labels)
	ds.Labels[nameLabel] = c.Name
	ds.Labels[ownerLabel] = string(cr.UID)
	pod.Labels[nameLabel] = c.Name
	pod.Annotations = maps.Clone(c.Annotations)
	volume := utils.TmpVolume("100Mi")
	volume.Name = "tmp"
	cp := ports()
	for i := range cp[:3] {
		cp[i].Name = ""
	}
	pod.Spec = core.PodSpec{
		ServiceAccountName: sa, SecurityContext: security, PriorityClassName: c.PriorityClassName,
		Tolerations: c.Tolerations, NodeSelector: c.NodeSelector, Affinity: c.Affinity,
		Volumes: []core.Volume{volume},
		Containers: []core.Container{{
			Name: c.Name, Image: c.Image, ImagePullPolicy: core.PullIfNotPresent,
			Args: c.ExtraArgs, SecurityContext: containerSecurity, Resources: c.Resources, Ports: cp,
			TerminationMessagePath: core.TerminationMessagePathDefault, TerminationMessagePolicy: core.TerminationMessageReadFile,
			VolumeMounts: []core.VolumeMount{{Name: "tmp", MountPath: "/tmp"}},
			Env: []core.EnvVar{
				{Name: "NODE_NAME", ValueFrom: &core.EnvVarSource{FieldRef: &core.ObjectFieldSelector{APIVersion: "v1", FieldPath: "spec.nodeName"}}},
				{Name: "REQUEST_TIMEOUT", Value: fmt.Sprint(c.RequestTimeout)},
				{Name: "TIMEOUT", Value: c.Timeout},
				{Name: "PACKETS_NUM", Value: fmt.Sprint(c.PacketsNum)},
				{Name: "PACKET_SIZE", Value: fmt.Sprint(c.PacketSize)},
				{Name: "CHECK_TARGET", Value: c.CheckTarget},
				{Name: "DISCOVER_ENABLE", Value: strconv.FormatBool(ptr.Deref(c.DiscoverEnable, true))},
				{Name: "LATENCY_TYPES", Value: c.LatencyTypes},
			},
		}},
	}
	return ds, nil
}
