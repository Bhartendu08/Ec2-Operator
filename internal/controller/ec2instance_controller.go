/*
Copyright 2025.
*/

package controller

import (
	"context"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"

	computev1 "github.com/Bhartendu08/Ec2-Operator/api/v1"
)

type Ec2InstanceReconciler struct {
	client.Client
	Scheme *runtime.Scheme
}

func (r *Ec2InstanceReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	l := log.FromContext(ctx)

	l.Info("=== RECONCILE LOOP STARTED ===", "namespace", req.Namespace, "name", req.Name)

	ec2Instance := &computev1.Ec2Instance{}
	if err := r.Get(ctx, req.NamespacedName, ec2Instance); err != nil {
		if errors.IsNotFound(err) {
			l.Info("Instance Deleted. No need to reconcile")
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}

	if !ec2Instance.DeletionTimestamp.IsZero() {
		l.Info("Has deletionTimestamp, Instance is being deleted")
		_, err := deleteEc2Instance(ctx, ec2Instance)
		if err != nil {
			l.Error(err, "Failed to delete EC2 instance")
			return ctrl.Result{Requeue: true}, err
		}

		controllerutil.RemoveFinalizer(ec2Instance, "ec2instance.compute.cloud.com")
		if err := r.Update(ctx, ec2Instance); err != nil {
			l.Error(err, "Failed to remove finalizer")
			return ctrl.Result{Requeue: true}, err
		}
		return ctrl.Result{}, nil
	}

	if ec2Instance.Status.InstanceID != "" {
		l.Info("Checking if AWS instance still exists", "instanceID", ec2Instance.Status.InstanceID)
		
		exists, state, err := r.checkAWSInstanceStatus(ctx, ec2Instance)
		if err != nil {
			l.Error(err, "Failed to check AWS instance status")
			return ctrl.Result{RequeueAfter: 30 * time.Second}, err
		}

		if !exists || state == string(ec2types.InstanceStateNameTerminated) {
			l.Info("Instance missing or terminated in AWS. Triggering re-creation.")
			ec2Instance.Status.InstanceID = "" 
			ec2Instance.Status.State = "Recreating"
			if err := r.Status().Update(ctx, ec2Instance); err != nil {
				return ctrl.Result{}, err
			}
			return ctrl.Result{Requeue: true}, nil
		}
		
		l.Info("Instance is healthy in AWS", "state", state)
		// FIXED: Changed from 5 minutes to 30 seconds for fast demo
		return ctrl.Result{RequeueAfter: 30 * time.Second}, nil
	}

	if !controllerutil.ContainsFinalizer(ec2Instance, "ec2instance.compute.cloud.com") {
		controllerutil.AddFinalizer(ec2Instance, "ec2instance.compute.cloud.com")
		if err := r.Update(ctx, ec2Instance); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{}, nil
	}

	l.Info("Creating new EC2 instance in AWS")
	createdInstanceInfo, err := createEc2Instance(ec2Instance)
	if err != nil {
		l.Error(err, "Failed to create EC2 instance")
		return ctrl.Result{RequeueAfter: 1 * time.Minute}, err
	}

	ec2Instance.Status.InstanceID = createdInstanceInfo.InstanceID
	ec2Instance.Status.State = createdInstanceInfo.State
	ec2Instance.Status.PublicIP = createdInstanceInfo.PublicIP
	ec2Instance.Status.PrivateIP = createdInstanceInfo.PrivateIP
	ec2Instance.Status.PublicDNS = createdInstanceInfo.PublicDNS
	ec2Instance.Status.PrivateDNS = createdInstanceInfo.PrivateDNS

	if err := r.Status().Update(ctx, ec2Instance); err != nil {
		l.Error(err, "Failed to update status")
		return ctrl.Result{}, err
	}

	l.Info("=== RECONCILE COMPLETED SUCCESSFULLY ===")
	// FIXED: Changed from 5 minutes to 30 seconds for fast demo
	return ctrl.Result{RequeueAfter: 30 * time.Second}, nil
}

func (r *Ec2InstanceReconciler) checkAWSInstanceStatus(ctx context.Context, ec2Instance *computev1.Ec2Instance) (bool, string, error) {
	ec2Client := awsClient(ec2Instance.Spec.Region)
	
	input := &ec2.DescribeInstancesInput{
		InstanceIds: []string{ec2Instance.Status.InstanceID},
	}

	result, err := ec2Client.DescribeInstances(ctx, input)
	if err != nil {
		return false, "", nil
	}

	if len(result.Reservations) == 0 || len(result.Reservations[0].Instances) == 0 {
		return false, "", nil
	}

	instance := result.Reservations[0].Instances[0]
	return true, string(instance.State.Name), nil
}

func (r *Ec2InstanceReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&computev1.Ec2Instance{}).
		Named("ec2instance").
		Complete(r)
}