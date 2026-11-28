package controller

import (
	"context"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	flagsmithv1alpha1 "github.com/neelshet/flagsmith-operator/api/v1alpha1"
	"github.com/neelshet/flagsmith-operator/internal/flagsmith"
)

const (
	healthyRequeueInterval = 60 * time.Second
	transientBackoff       = 15 * time.Second
	warehouseDocURL        = "https://docs.flagsmith.com/experimentation/connect-a-warehouse"
)

// ClientFactory creates a Flagsmith API client.
type ClientFactory func(apiURL, apiKey string) (flagsmith.Client, error)

// FlagsmithConnectionReconciler reconciles a FlagsmithConnection object.
type FlagsmithConnectionReconciler struct {
	client.Client
	Scheme        *runtime.Scheme
	Recorder      record.EventRecorder
	ClientFactory ClientFactory
}

// +kubebuilder:rbac:groups=flagsmith.operator.dev,resources=flagsmithconnections,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=flagsmith.operator.dev,resources=flagsmithconnections/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=flagsmith.operator.dev,resources=flagsmithconnections/finalizers,verbs=update
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=events,verbs=create;patch
// +kubebuilder:rbac:groups=coordination.k8s.io,resources=leases,verbs=get;list;watch;create;update;patch;delete

// Reconcile reconciles a FlagsmithConnection resource.
func (r *FlagsmithConnectionReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	var conn flagsmithv1alpha1.FlagsmithConnection
	if err := r.Get(ctx, req.NamespacedName, &conn); err != nil {
		if apierrors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}

	// 1. Read Secret (never cache, never log the key)
	apiKey, secretErr := r.readSecretKey(ctx, conn.Namespace, conn.Spec.CredentialsSecretRef)
	if secretErr != nil {
		r.setConditionAndEvent(&conn, flagsmithv1alpha1.ConditionReachable, metav1.ConditionFalse,
			flagsmithv1alpha1.ReasonSecretNotFound, secretErr.Error(), corev1.EventTypeWarning)
		r.setConditionAndEvent(&conn, flagsmithv1alpha1.ConditionAuthenticated, metav1.ConditionFalse,
			flagsmithv1alpha1.ReasonSecretNotFound, secretErr.Error(), corev1.EventTypeWarning)
		r.setConditionAndEvent(&conn, flagsmithv1alpha1.ConditionWarehouseConnected, metav1.ConditionFalse,
			flagsmithv1alpha1.ReasonSecretNotFound, secretErr.Error(), corev1.EventTypeWarning)

		if err := r.updateStatus(ctx, &conn); err != nil {
			return ctrl.Result{}, err
		}
		// Secret errors are terminal until secret is created/updated or connection spec changes
		return ctrl.Result{}, nil
	}

	// 2. Initialize Flagsmith client
	fsClient, err := r.newClient(conn.Spec.APIURL, apiKey)
	if err != nil {
		r.setConditionAndEvent(&conn, flagsmithv1alpha1.ConditionReachable, metav1.ConditionFalse,
			flagsmithv1alpha1.ReasonHostUnreachable, fmt.Sprintf("invalid apiURL: %v", err), corev1.EventTypeWarning)
		if err := r.updateStatus(ctx, &conn); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{}, nil
	}

	// 3. Reachability check
	if err := fsClient.CheckReachability(ctx); err != nil {
		r.setConditionAndEvent(&conn, flagsmithv1alpha1.ConditionReachable, metav1.ConditionFalse,
			flagsmithv1alpha1.ReasonHostUnreachable, "Flagsmith host is unreachable", corev1.EventTypeWarning)
		r.setConditionAndEvent(&conn, flagsmithv1alpha1.ConditionAuthenticated, metav1.ConditionFalse,
			flagsmithv1alpha1.ReasonHostUnreachable, "Host unreachable", corev1.EventTypeWarning)
		r.setConditionAndEvent(&conn, flagsmithv1alpha1.ConditionWarehouseConnected, metav1.ConditionFalse,
			flagsmithv1alpha1.ReasonHostUnreachable, "Host unreachable", corev1.EventTypeWarning)

		if err := r.updateStatus(ctx, &conn); err != nil {
			return ctrl.Result{}, err
		}
		if flagsmith.IsTransient(err) {
			return ctrl.Result{RequeueAfter: transientBackoff}, nil
		}
		return ctrl.Result{}, nil
	}
	r.setConditionAndEvent(&conn, flagsmithv1alpha1.ConditionReachable, metav1.ConditionTrue,
		flagsmithv1alpha1.ReasonConnectionValid, "Flagsmith API is reachable", corev1.EventTypeNormal)

	// 4. Authentication check
	if err := fsClient.CheckAuthentication(ctx); err != nil {
		r.setConditionAndEvent(&conn, flagsmithv1alpha1.ConditionAuthenticated, metav1.ConditionFalse,
			flagsmithv1alpha1.ReasonAuthenticationError, "Invalid or unauthorized Flagsmith API key", corev1.EventTypeWarning)
		r.setConditionAndEvent(&conn, flagsmithv1alpha1.ConditionWarehouseConnected, metav1.ConditionFalse,
			flagsmithv1alpha1.ReasonAuthenticationError, "Authentication failed", corev1.EventTypeWarning)

		if err := r.updateStatus(ctx, &conn); err != nil {
			return ctrl.Result{}, err
		}
		if flagsmith.IsTransient(err) {
			return ctrl.Result{RequeueAfter: transientBackoff}, nil
		}
		return ctrl.Result{}, nil
	}
	r.setConditionAndEvent(&conn, flagsmithv1alpha1.ConditionAuthenticated, metav1.ConditionTrue,
		flagsmithv1alpha1.ReasonConnectionValid, "Authenticated successfully with Flagsmith", corev1.EventTypeNormal)

	// 5. Project resolution
	projectID, err := fsClient.ResolveProject(ctx, conn.Spec.Project)
	if err != nil {
		r.setConditionAndEvent(&conn, flagsmithv1alpha1.ConditionAuthenticated, metav1.ConditionFalse,
			flagsmithv1alpha1.ReasonProjectNotFound, fmt.Sprintf("Project %q not found", conn.Spec.Project), corev1.EventTypeWarning)
		if err := r.updateStatus(ctx, &conn); err != nil {
			return ctrl.Result{}, err
		}
		if flagsmith.IsTransient(err) {
			return ctrl.Result{RequeueAfter: transientBackoff}, nil
		}
		return ctrl.Result{}, nil
	}
	conn.Status.ProjectID = projectID

	// 6. Warehouse connection check
	whList, err := fsClient.ListWarehouseConnections(ctx, conn.Spec.EnvironmentKey)
	if err != nil {
		r.setConditionAndEvent(&conn, flagsmithv1alpha1.ConditionWarehouseConnected, metav1.ConditionFalse,
			flagsmithv1alpha1.ReasonWarehouseMissing, fmt.Sprintf("Failed to query warehouses: %v", err), corev1.EventTypeWarning)
		if err := r.updateStatus(ctx, &conn); err != nil {
			return ctrl.Result{}, err
		}
		if flagsmith.IsTransient(err) {
			return ctrl.Result{RequeueAfter: transientBackoff}, nil
		}
		return ctrl.Result{}, nil
	}

	if len(whList) == 0 {
		msg := fmt.Sprintf("No warehouse connected to environment; experimentation requires a warehouse connection. See %s", warehouseDocURL)
		r.setConditionAndEvent(&conn, flagsmithv1alpha1.ConditionWarehouseConnected, metav1.ConditionFalse,
			flagsmithv1alpha1.ReasonWarehouseMissing, msg, corev1.EventTypeWarning)
	} else {
		msg := fmt.Sprintf("%d warehouse connection(s) configured (type: %s, status: %s)", len(whList), whList[0].WarehouseType, whList[0].Status)
		r.setConditionAndEvent(&conn, flagsmithv1alpha1.ConditionWarehouseConnected, metav1.ConditionTrue,
			flagsmithv1alpha1.ReasonWarehouseConnected, msg, corev1.EventTypeNormal)
	}

	// Update status
	if err := r.updateStatus(ctx, &conn); err != nil {
		logger.Error(err, "Failed to update FlagsmithConnection status")
		return ctrl.Result{}, err
	}

	// Requeue periodically to detect drift
	return ctrl.Result{RequeueAfter: healthyRequeueInterval}, nil
}

func (r *FlagsmithConnectionReconciler) readSecretKey(ctx context.Context, namespace string, ref flagsmithv1alpha1.SecretKeySelector) (string, error) {
	var secret corev1.Secret
	if err := r.Get(ctx, types.NamespacedName{Namespace: namespace, Name: ref.Name}, &secret); err != nil {
		if apierrors.IsNotFound(err) {
			return "", fmt.Errorf("secret %q not found in namespace %q", ref.Name, namespace)
		}
		return "", fmt.Errorf("error reading secret %q: %v", ref.Name, err)
	}

	val, ok := secret.Data[ref.Key]
	if !ok || len(val) == 0 {
		return "", fmt.Errorf("key %q not found or empty in secret %q", ref.Key, ref.Name)
	}

	return string(val), nil
}

func (r *FlagsmithConnectionReconciler) newClient(apiURL, apiKey string) (flagsmith.Client, error) {
	if r.ClientFactory != nil {
		return r.ClientFactory(apiURL, apiKey)
	}
	return flagsmith.NewHTTPClient(apiURL, apiKey)
}

func (r *FlagsmithConnectionReconciler) setConditionAndEvent(
	conn *flagsmithv1alpha1.FlagsmithConnection,
	condType string,
	status metav1.ConditionStatus,
	reason, message string,
	eventType string,
) {
	prior := meta.FindStatusCondition(conn.Status.Conditions, condType)

	// Emit Event ONLY when condition status transitions or reason changes
	if prior == nil || prior.Status != status || prior.Reason != reason {
		if r.Recorder != nil {
			r.Recorder.Event(conn, eventType, reason, message)
		}
	}

	meta.SetStatusCondition(&conn.Status.Conditions, metav1.Condition{
		Type:               condType,
		Status:             status,
		ObservedGeneration: conn.Generation,
		LastTransitionTime: metav1.Now(),
		Reason:             reason,
		Message:            message,
	})
}

func (r *FlagsmithConnectionReconciler) updateStatus(ctx context.Context, conn *flagsmithv1alpha1.FlagsmithConnection) error {
	conn.Status.ObservedGeneration = conn.Generation
	return r.Status().Update(ctx, conn)
}

// SetupWithManager sets up the controller with the Manager and watches Secrets.
func (r *FlagsmithConnectionReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&flagsmithv1alpha1.FlagsmithConnection{}).
		// Watch secrets referenced by FlagsmithConnections
		Watches(
			&corev1.Secret{},
			handler.EnqueueRequestsFromMapFunc(r.findConnectionsForSecret),
		).
		Complete(r)
}

// findConnectionsForSecret maps Secret updates to FlagsmithConnection reconcile requests.
func (r *FlagsmithConnectionReconciler) findConnectionsForSecret(ctx context.Context, obj client.Object) []reconcile.Request {
	secret, ok := obj.(*corev1.Secret)
	if !ok {
		return nil
	}

	var connList flagsmithv1alpha1.FlagsmithConnectionList
	if err := r.List(ctx, &connList, client.InNamespace(secret.Namespace)); err != nil {
		return nil
	}

	var reqs []reconcile.Request
	for _, conn := range connList.Items {
		if conn.Spec.CredentialsSecretRef.Name == secret.Name {
			reqs = append(reqs, reconcile.Request{
				NamespacedName: types.NamespacedName{
					Namespace: conn.Namespace,
					Name:      conn.Name,
				},
			})
		}
	}
	return reqs
}
